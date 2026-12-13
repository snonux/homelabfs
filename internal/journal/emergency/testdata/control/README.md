# EM04 control-object fixtures

Each `<name>.hex` file holds one vector as lowercase hex on a single line;
`manifest.json` pins its length and SHA-256. Neither generator in
`docs/spec/Emergency-format.md` emits these objects, so `control_fixture.py`
extends them: its helpers are copied from the generators and each payload
follows the exact field order of its kind row (l.396–403, l.664) and of the
2.1 Plan (D9). The 2.1 history, cut, tag-3 authority ref and observation are
the EM01 2.1 generator's own bytes. It was run once with `python3 -I` on
2026-12-13. These are fixture bytes, not spec-table vectors: refs and hashes
name no real object and the frontier signature is verified by no key.

Vectors: `plan_object` (2.0) and `plan21_object` (2.1, envelope minor 1),
`selection_object`, `control_object`, `grant_object`, `loss_identity_object`,
`launch_evidence_object`, `revocation_object`, `frontier_object` (all 2.0),
`frontier_signing_input` and `control_pointer` (the 50-byte `HFS2PTR` form
naming a kind-4 control object).
