# EM06 checkpoint, exit and migration fixtures

Each `<name>.hex` file holds one vector as lowercase hex on a single line;
`manifest.json` pins its length and SHA-256. Neither generator in
`docs/spec/Emergency-format.md` emits these objects, so
`checkpoint_fixture.py` extends them: its helpers are copied from the
generators and each payload follows the exact field order of its kind row
(object kinds 10–20) and the 2.1 changes of D4, D7 and D8. The 2.1 history,
tag-3 authority ref and encoding-3 record ref are the EM01 2.1 generator's
own bytes. It was run once with `python3 -I` on 2026-12-13. These are fixture
bytes, not spec-table vectors: refs and hashes name no real object, and the
replacement's embedded frame is a synthetic `HFSJREC` byte string whose only
checked facts are its magic and its SHA-256.

Vectors: `checkpoint_object`, `archive_object`, `retention_object`,
`exit_prepare_object`, `exit_committed_object`, `migration_object` and their
2.1 forms (`*21_object`, envelope minor 1), `snapshot_object`,
`retrieval_object`, `final_cut_object`, `replacement_object`,
`publication_object` (2.0), and the major-2 `format.json` markers
`data_marker`, `journal_marker` (minor 0) and `data21_marker` (minor 1),
hex-encoded with their final LF.
