# Emergency-format 2.0 golden fixtures (EM02)

Each `<name>.hex` file holds one vector as lowercase hex on a single line.
`manifest.json` pins each vector's byte length and the SHA-256 of its exact
bytes. Later emergency codec tasks (EM03-EM06) consume these files; do not
regenerate or edit accepted bytes. A schema change needs a new version.

## Normative generator vectors (25 files)

Source: the Python generator in `docs/spec/Emergency-format.md`, code lines
899-1203 (the fenced block opened at l.898). It was run once, unchanged, with
`python3 -I` on 2026-12-13. Its 25 printed `name length hex sha256` lines
became these files. Each length and digest equals the pinned table at
Emergency-format.md l.1226-1250.

Files: `normal_authority`, `emergency_object`, `emergency_authority`,
`normal_ref`, `normal_v2_ref`, `emergency_ref`, `old_id`, `new_id`,
`later_id`, `e_commit`, `e_protect`, `e_abort_candidate`, `class3_document`,
`legacy_binding`, `lifted_binding`, `legacy_decision_ref`,
`lifted_decision_ref`, `legacy_result`, `lifted_result`,
`successor_descriptor`, `prospective_ref`, `e_checkpoint`,
`e_checkpoint_protect`, `normal_checkpoint_acceptance`,
`emergency_checkpoint_acceptance`.

EM02 itself decodes only `emergency_object` (the `HFS2OBJ` envelope, kind 1)
and checks the `ObjectRef` inside `emergency_authority`. The other vectors are
committed for EM03-EM06.

## Approval vectors (2 files, not normative)

The spec generator has no Approval (kind 5) vector. `approval_fixture.py`
extends it: it copies the generator's helpers and encodes the kind-5 row
(Emergency-format.md l.399) with fixed synthetic values. Its output became
`approval_payload` and `approval_object`. These pin the Go codec against an
independent encoder. They are fixture bytes, not spec-table vectors; the
signature is a fixed value that no key verifies.
