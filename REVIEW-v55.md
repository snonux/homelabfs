Review round 1 for task v55

Branch `claude/homelabfs-docs-stage-2-q8d8sl` (11 commits on ef4ac25b, tip
edac42d), reviewed against its merge base ef4ac25b. Host `uname -n`: `vm`
(cloud container; no `ask` CLI and no `crap-check.sh` here, so neither was
run; neither counts as a blocker).

Checks run:
- `python3 tools/docs/split_doc.py verify`: OK for all 8 splits
  (Emergency-format 2541, Backup-policy 1088, Journal-format 927, Emergency
  919, Checkpoints 1001, Transactions 961, Preferred-owner 680,
  spec/tla/README 2182 source lines; every old anchor resolves).
- `python3 tools/docs/summary_blocks.py verify`: OK, 53 docs differ from the
  base only by the inserted block.
- `python3 tools/docs/status_log.py verify docs/Status-log.md`: VERIFY PASS.
- `check_readme_size.py`, `check_doc_size.py`, `doc_index.py check`
  (179/200 lines, 17344/24576 bytes), `check_links.py --live` (132 files):
  all OK. `cd tools/docs && python3 -m unittest`: 49 OK as root and 49 OK as
  uid 65534 (the non-root unsafe-owner leg ran, not skipped).
- Independent byte check (own script, not split_doc.py): for Emergency-format
  and Checkpoints, title + kept text + every part's moved text, concatenated,
  equals the doc at ef4ac25b after masking only `](target)`: identical (2541
  and 1001 lines; 6 and 7 lines differ before masking, all rebased link
  targets such as `Takeover.md` -> `../Takeover.md` and
  `#e6-...` -> `02-rc05-....md#e6-...`).
- `go vet` and `go test -count=1` and `go test -race -count=1
  ./internal/journal/emergency/`: ok.
- Mutants killed on the golden tests (6/6): parts skipped (0 rows, addendum
  not found), parts in reverse order (25/9 rows swapped), part 5 not read
  (0 of 9), one 2.0 row deleted (24 of 25), one 2.1 sha changed, parts
  folder gone ("parts not found"). A silently empty table fails: both tests
  pin exact row counts (25, 9) and fail on a missing glob.
- Mutants killed on tools/docs (5/5): toplevel check removed (M5 test
  fails), `is_file` filter removed (M6), OSError not caught (M7),
  CalledProcessError not caught (unsafe owner, 7 tests error), summary check
  accepting any `> **What:**` line.
- Anchors: no Go, shell, Python, TLA+ or YAML file cites a split doc by
  `#anchor`; all 24 quoted section titles cited from Go
  (`Emergency.md "..."` etc.) still exist verbatim in the index or parts.
  Line citations (`Emergency-format.md l.405`) refer to the old file; each
  index's parts table maps old line ranges.
- Scope: non-Markdown changes are only `tools/docs/*` and the two golden
  tests; no Go production code, no testdata, golden fixture, manifest or
  format byte changed; Takeover, Replication-protocol, Simulation and
  Normal-format untouched (no Cache domain rule check needed). No test at
  the base was removed (23 Python tests added, none deleted).
- CI (`.github/workflows/docs.yml`, unchanged): the summary-block check runs
  (inside `check_doc_size.py`); `check_links.py` does not.
- Race failures in normalnode, controlledruntime, viewcontrol and simtest:
  not caused by this diff, which touches no Go code in those packages (or
  anywhere outside the two `_test.go` files).
- Safety-spec summaries (Durability, Emergency-format index and 6 parts,
  Emergency index and 3 parts, Checkpoints, Journal-format, Transactions and
  their parts): each is descriptive only (what, when, sections), states no
  rule, and each ends "This summary is not normative; the text below
  decides." None states a rule wrongly or more weakly.
- Trial merge with current origin/main (c8ddf0f, task 655 merged after the
  base): see NON-BLOCKING 1.

BLOCKING: none

NON-BLOCKING:
1. Merge before landing: the branch no longer merges cleanly with
   origin/main. `docs/NFS1-result.md` conflicts (both sides added a summary
   block; main's `> **Summary (not normative...)` form is accepted by
   `has_summary`), and after the merge `check_doc_size.py` fails on
   `docs/NFS2-result.md` (153 lines, new in 655, no summary block), which
   would turn the docs workflow red on main. See it with a trial merge then
   `python3 tools/docs/check_doc_size.py`. Fix in the merge: keep one block in
   NFS1-result.md, add one to NFS2-result.md, rerun the checks.
2. `check_links.py --live` is not in `.github/workflows/docs.yml`. It passes
   on the tree and takes 0.3 s; add it so a broken anchor fails CI.
3. Index headroom (179 lines now, 180 after merging main, limit 200): the
   five remaining oversized docs (Takeover, Replication-protocol,
   Simulation, Normal-format, Storage-core) will add roughly 25 or more part
   lines. Proposal for the next round: one line per parts folder under its
   doc, for example
   `  - parts: [01](spec/Checkpoints/01-...md) · [02](...) · [03](...)`,
   with the part titles left to the doc's own parts table; that frees 21
   lines today and keeps one line per split later. Raise the line limit only
   if that is not enough.
4. `internal/viewcontrol/README.md` (955 lines) was on the split order but
   was not split, and no commit says why. It is classed as history (frozen
   zq3 package notes in `doc_index.py` HISTORY), so task item 3 (frozen docs
   are not split) covers it; record that decision on the task.
5. The five docs still in `oversized-docs.txt` (including
   `docs/design/Storage-core.md`, which was not on the in-flight list) have
   no summary block, because adding lines would raise their recorded count.
   This is documented in `check_doc_size.py`; record it on the task and add
   the blocks when they are split.
6. `docs/spec/Emergency.md` summary says "(unimplemented design contract)"
   and `Transactions.md` says "(unimplemented)". Both echo the old status
   lines (kr3, hz3) faithfully, but Emergency's own parts now say
   "Implemented by `internal/emergency/registry`" and similar for
   EM12-EM17. This is conservative, not a weakened rule; consider "design
   contract; EM11-EM17 packages exist under internal/emergency".
7. `docs/spec/Checkpoints/03-step-lists-and-v1-local.md` and the parts table
   omit "D04 and D05 simulation step lists" (a `###` heading in that part)
   from **Sections:**, though **When:** names it.
8. `split_doc.py verify` is 64 lines; split it below 50 lines next time the
   file is touched.

Verdict: PASS
