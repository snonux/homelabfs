# Emergency-format 2.1 golden fixtures (EM03)

Source: the second Python generator in `docs/spec/Emergency-format.md`
("2.1 golden vectors and negative cases", EM01 addendum). It was run once,
unchanged, with `python3 -I` on 2026-12-13. Its nine printed
`name length hex sha256` lines became these files; `manifest.json` pins each
length and digest, which equal the addendum's pinned table. The trailing
`authority_hash` line is checked in `TestCheckNormal3Authority`.

EM03 decodes `normal3_record_ref`, `normal3_authority_ref` (also as the
tag-3 SuccessorDescriptor), `normal3_prospective_ref`, `request_id_tag3` and
`normal3_authority_object`. `normal3_cut`, `emergency_cut`, `history3` and
`policy_observation` are committed for later codec tasks. Do not regenerate or
edit accepted bytes.
