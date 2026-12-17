# Emergency-capable format 2.0

> **What:** the emergency-capable on-disk format 2.0 and its normal3
> composition 2.1 (safety spec): objects, references, journal frames, golden
> vectors and the EM decision addenda. **When:** before touching
> internal/journal/emergency, its fixtures or the emergency codecs; load only
> the part that holds the object or decision you need. **Parts:** 6, in the
> table below; every old section link lands in the section map at the end.
> This summary is not normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

Status: mandatory future representation contract for `qw3`, 2026-10-28.
Unimplemented. [Emergency](Emergency.md) supplies the operational predicates;
this document fixes their representation and compatibility boundary. It grants
no activation, loss selection, installation, SSH, mount, VM or disruptive test
authority. Only disposable lab/canary recovery units and synthetic data are in
scope. `rr3` implements version foundations; `rw3` implements these codecs and
reader gates before `lr3` can implement activation. The shared `fsapi` v1 API,
normal codec, backing-store implementation and models are unchanged here. Composition with normal 3.0 is format 2.1 ([EM01 addendum](#normal3-composition-emergency-format-21-em01-addendum)).

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Emergency-format.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Primitives, references, journal 2.0 and bindings](Emergency-format/01-objects-references-journal.md) | Versions, primitives and bounded objects; Tagged references and authority; Journal 2.0: complete derivation and local proofs; Exact comparison of retained normal bindings and results | 12-325 |
| [2. Control, loss identity and checkpoint objects](Emergency-format/02-control-loss-checkpoint-objects.md) | Singleton control, plans, approvals and admission; Loss identities, registration and routing before paths; Checkpoint, coverage, archive, final exit and migration objects | 326-808 |
| [3. Reader gates, golden vectors and EM02](Emergency-format/03-gates-and-golden-vectors.md) | Reader, transport, boot and whole-unit migration gates; Golden vectors and negative conformance; EM02 primitive decisions | 809-1337 |
| [4. Format 2.1: normal3 composition, D1-D11](Emergency-format/04-format-2-1-decisions.md) | D1. Version 2.1, normal3 only; D2. RecordRef encoding 3 names a normal3 frame; D3. AuthorityRef tag 3 is a normal3 closure authority; D4. Histories, cuts and exclusions over normal3; D5. Journal 2.1: emergency frames only; normal history is normal3; D6. Emergency streams are the designated node's own streams (G3); D7. Exit installs normal3 successor authorities (G2); D8. E Checkpoint (kind 10) and the normal3 closure checkpoint; D9. The Plan binds the observed coordination policy and loss_hold (G4); D10. Request identity in 2.1; D11. LaunchEvidence verifier in simulations (G12) | 1338-1867 |
| [5. Format 2.1: transport, golden vectors, open questions](Emergency-format/05-format-2-1-vectors.md) | Transport and objects in 2.1; 2.1 golden vectors and negative cases; Open questions (not decided here) | 1868-2114 |
| [6. EM03 to EM17 implementation decisions](Emergency-format/06-em-decisions.md) | EM03 tagged-reference and identity decisions; EM04 control-object decisions; EM06 checkpoint, coverage, archive, exit and migration decisions; EM05 journal 2.0 frame and graph decisions; EM11 registry decisions; EM17 emergency retention decisions | 2115-2541 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="versions-primitives-and-bounded-objects"></a>[Versions, primitives and bounded objects](Emergency-format/01-objects-references-journal.md#versions-primitives-and-bounded-objects)
- <a id="tagged-references-and-authority"></a>[Tagged references and authority](Emergency-format/01-objects-references-journal.md#tagged-references-and-authority)
- <a id="journal-20-complete-derivation-and-local-proofs"></a>[Journal 2.0: complete derivation and local proofs](Emergency-format/01-objects-references-journal.md#journal-20-complete-derivation-and-local-proofs)
- <a id="exact-comparison-of-retained-normal-bindings-and-results"></a>[Exact comparison of retained normal bindings and results](Emergency-format/01-objects-references-journal.md#exact-comparison-of-retained-normal-bindings-and-results)
- <a id="singleton-control-plans-approvals-and-admission"></a>[Singleton control, plans, approvals and admission](Emergency-format/02-control-loss-checkpoint-objects.md#singleton-control-plans-approvals-and-admission)
- <a id="loss-identities-registration-and-routing-before-paths"></a>[Loss identities, registration and routing before paths](Emergency-format/02-control-loss-checkpoint-objects.md#loss-identities-registration-and-routing-before-paths)
- <a id="checkpoint-coverage-archive-final-exit-and-migration-objects"></a>[Checkpoint, coverage, archive, final exit and migration objects](Emergency-format/02-control-loss-checkpoint-objects.md#checkpoint-coverage-archive-final-exit-and-migration-objects)
- <a id="reader-transport-boot-and-whole-unit-migration-gates"></a>[Reader, transport, boot and whole-unit migration gates](Emergency-format/03-gates-and-golden-vectors.md#reader-transport-boot-and-whole-unit-migration-gates)
- <a id="golden-vectors-and-negative-conformance"></a>[Golden vectors and negative conformance](Emergency-format/03-gates-and-golden-vectors.md#golden-vectors-and-negative-conformance)
- <a id="em02-primitive-decisions"></a>[EM02 primitive decisions](Emergency-format/03-gates-and-golden-vectors.md#em02-primitive-decisions)
- <a id="normal3-composition-emergency-format-21-em01-addendum"></a>[Normal3 composition: emergency format 2.1 (EM01 addendum)](Emergency-format/04-format-2-1-decisions.md#normal3-composition-emergency-format-21-em01-addendum)
  - <a id="d1-version-21-normal3-only"></a>[D1. Version 2.1, normal3 only](Emergency-format/04-format-2-1-decisions.md#d1-version-21-normal3-only)
  - <a id="d2-recordref-encoding-3-names-a-normal3-frame"></a>[D2. RecordRef encoding 3 names a normal3 frame](Emergency-format/04-format-2-1-decisions.md#d2-recordref-encoding-3-names-a-normal3-frame)
  - <a id="d3-authorityref-tag-3-is-a-normal3-closure-authority"></a>[D3. AuthorityRef tag 3 is a normal3 closure authority](Emergency-format/04-format-2-1-decisions.md#d3-authorityref-tag-3-is-a-normal3-closure-authority)
  - <a id="d4-histories-cuts-and-exclusions-over-normal3"></a>[D4. Histories, cuts and exclusions over normal3](Emergency-format/04-format-2-1-decisions.md#d4-histories-cuts-and-exclusions-over-normal3)
  - <a id="d5-journal-21-emergency-frames-only-normal-history-is-normal3"></a>[D5. Journal 2.1: emergency frames only; normal history is normal3](Emergency-format/04-format-2-1-decisions.md#d5-journal-21-emergency-frames-only-normal-history-is-normal3)
  - <a id="d6-emergency-streams-are-the-designated-nodes-own-streams-g3"></a>[D6. Emergency streams are the designated node's own streams (G3)](Emergency-format/04-format-2-1-decisions.md#d6-emergency-streams-are-the-designated-nodes-own-streams-g3)
  - <a id="d7-exit-installs-normal3-successor-authorities-g2"></a>[D7. Exit installs normal3 successor authorities (G2)](Emergency-format/04-format-2-1-decisions.md#d7-exit-installs-normal3-successor-authorities-g2)
  - <a id="d8-e-checkpoint-kind-10-and-the-normal3-closure-checkpoint"></a>[D8. E Checkpoint (kind 10) and the normal3 closure checkpoint](Emergency-format/04-format-2-1-decisions.md#d8-e-checkpoint-kind-10-and-the-normal3-closure-checkpoint)
  - <a id="d9-the-plan-binds-the-observed-coordination-policy-and-loss_hold-g4"></a>[D9. The Plan binds the observed coordination policy and loss_hold (G4)](Emergency-format/04-format-2-1-decisions.md#d9-the-plan-binds-the-observed-coordination-policy-and-loss_hold-g4)
  - <a id="d10-request-identity-in-21"></a>[D10. Request identity in 2.1](Emergency-format/04-format-2-1-decisions.md#d10-request-identity-in-21)
  - <a id="d11-launchevidence-verifier-in-simulations-g12"></a>[D11. LaunchEvidence verifier in simulations (G12)](Emergency-format/04-format-2-1-decisions.md#d11-launchevidence-verifier-in-simulations-g12)
  - <a id="transport-and-objects-in-21"></a>[Transport and objects in 2.1](Emergency-format/05-format-2-1-vectors.md#transport-and-objects-in-21)
  - <a id="21-golden-vectors-and-negative-cases"></a>[2.1 golden vectors and negative cases](Emergency-format/05-format-2-1-vectors.md#21-golden-vectors-and-negative-cases)
  - <a id="open-questions-not-decided-here"></a>[Open questions (not decided here)](Emergency-format/05-format-2-1-vectors.md#open-questions-not-decided-here)
- <a id="em03-tagged-reference-and-identity-decisions"></a>[EM03 tagged-reference and identity decisions](Emergency-format/06-em-decisions.md#em03-tagged-reference-and-identity-decisions)
- <a id="em04-control-object-decisions"></a>[EM04 control-object decisions](Emergency-format/06-em-decisions.md#em04-control-object-decisions)
- <a id="em06-checkpoint-coverage-archive-exit-and-migration-decisions"></a>[EM06 checkpoint, coverage, archive, exit and migration decisions](Emergency-format/06-em-decisions.md#em06-checkpoint-coverage-archive-exit-and-migration-decisions)
- <a id="em05-journal-20-frame-and-graph-decisions"></a>[EM05 journal 2.0 frame and graph decisions](Emergency-format/06-em-decisions.md#em05-journal-20-frame-and-graph-decisions)
- <a id="em11-registry-decisions"></a>[EM11 registry decisions](Emergency-format/06-em-decisions.md#em11-registry-decisions)
- <a id="em17-emergency-retention-decisions"></a>[EM17 emergency retention decisions](Emergency-format/06-em-decisions.md#em17-emergency-retention-decisions)
