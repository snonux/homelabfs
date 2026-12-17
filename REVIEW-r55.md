# Review round 1 for task r55 (with s55; docs stage 1, lean README)

Branch reviewed: `claude/homelabfs-lean-readme-1qfcjr` at `2f5b952`
(commits `b7969b8` pure move, `ef797b3` lean README and checks, `2f5b952`
merge of main at `83a79eb`), against `origin/main` at `17cac4b`.
Reviewer host: `uname -n` = `vm` (cloud container). There is no `ask` CLI and
no `crap-check.sh` here, so neither ran; neither is a blocker (and no Go code
changed).

```text
Review round 1 for task r55
Checks run:
- git diff origin/main...origin/claude/homelabfs-lean-readme-1qfcjr: 19 files,
  only *.md and tools/docs/ (no .go, no workflow, no golden/format file).
- python3 tools/docs/check_readme_size.py -> OK, 99 lines, 4973 bytes (rc 0)
- python3 tools/docs/check_doc_size.py -> OK, 102 live docs, 12 exempt (rc 0)
- python3 tools/docs/doc_index.py check -> OK, 149 lines, 13125 bytes (rc 0)
- python3 tools/docs/status_log.py verify docs/Status-log.md -> VERIFY PASS:
  176/176 entries, 0 missing, 0 count mismatches, byte-identical after
  un-rebasing (775 lines, 165261 bytes), Code-tour byte-identical (797-858),
  parts 95/251/75/191/184 lines, 194 links in 8 files, no consumers.
- status_log.py verify with docs/Index.md, Status-log, AGENTS, Direction,
  Test-automation as extra files -> 317 links in 12 files, VERIFY PASS.
- Independent check (my own scripts, not the worker's):
  * README.md lines 15-789 at 0bbb681c vs. the five parts concatenated (headers
    stripped, blank separator between parts): 775 = 775 lines, identical once
    every ](target) is masked; the 226 differing lines differ only in link
    targets (../../ and ../ rebases). Code-tour body vs. lines 797-858: same.
  * 0bbb681c..83a79eb (merge base) did not touch README.md, so the branch's
    source revision is the merge base's README: nothing between them is lost.
  * 10 random entries (seed 55) each found exactly once in docs/status-log/
    (d45 run, 645, s35, f45, distributed-core bullet, 145, SN10/315,
    replication split, 945, 345); the 455 (NFS1 GO) and 555 (NFS2) entries are
    in 01-recent-entries.md; i55 and z45 are not (they reached main after
    83a79eb, see the merge items below).
  * Own link checker over README.md, docs/Index.md, docs/Status-log.md,
    docs/Code-tour.md, docs/status-log/*.md: 304 relative links, 0 missing
    files, 0 missing anchors.
- Red first reproduced: old README (0bbb681c) -> FAIL 942 lines > 150; 180158
  bytes > 12288 (rc 1). Empty oversized-docs.txt -> FAIL Backup-policy.md 1088
  lines > 600 (and the others) (rc 1). docs/Index.md removed -> FAIL stale
  (rc 1). Current main's README -> FAIL 958 lines, 183276 bytes (rc 1).
- cd tools/docs && python3 -m unittest: 20 tests OK as root and as uid 65534
  (nobody).
- Mutants (6 run): readme `lines >= max_lines` KILLED; `lines += 0` (unterminated
  last line) KILLED; doc_size `n > exempt+5` KILLED; `n < recorded-1000`
  KILLED; `n <= max_lines+1` KILLED; readme `size > max_bytes+1` SURVIVED.
- AGENTS.md diff vs main: one hunk only, lines 67-70 ("Keep README.md current"
  paragraph) replaced by the documentation rule; every hard safety rule line
  is unchanged.
- Simulated merge of origin/main (17cac4b) into the branch, keeping the
  branch's README: README.md conflicts (only file); then check_doc_size FAIL
  (Normal-format 1217 > 1215, Replication-protocol 2126 > 1950), doc_index
  check FAIL (stale), status_log verify PASS, README check OK.
- Go: no .go file changed, so go build/test/-race were not rerun; crap-check
  not available here.
BLOCKING: none
NON-BLOCKING:
1. tools/docs/test_check_readme_size.py:20 - the 12 KiB byte boundary is not
   pinned: mutant `size > max_bytes + 1` survives (test only uses
   max_bytes=len(data) and a far-over case). Add a 12288-byte pass and a
   12289-byte fail case.
2. .github/workflows/ci.yml:6-9 - the workflow only runs on workflow_dispatch
   and on pushes to codex/linux-fuse-ci-20261029, so adding the step in
   docs/Test-automation.md "Documentation checks" (which is otherwise correct:
   `check` job, before Vet, right indentation, no git history needed) will not
   run the checks on main or PRs. The doc's "To enable them" overstates this;
   the orchestrator should know.
3. docs/Index.md / tools/docs/doc_index.py:157-158 - docs/lab/results/ and
   docs/lab/*.md are filed under "History: do not load unless needed" as
   "zq3 and earlier", but AGENTS.md now sends every new lab run (including NFS
   gate runs) to docs/lab/results. Those globs also exempt any new file there
   from the "one line in docs/Index.md" rule. Narrow the glob or relabel.
4. The summary-block rule (new or changed docs over 150 lines) is not checked
   by any script; AGENTS.md says "The checks are in docs/Test-automation.md",
   which a reader may take to cover it. Say it is reviewer-checked only.
5. README.md:21-24 - true against NFS-guest-path.md and Progress-report.md, but
   it could state the numbers the gate docs use: NFS1 GO (7 of 7 runs), NFS2
   23 of 23 steps. "are wired" behind all_origin for R21/R22 is as worded in
   Progress-report.md, though no daemon key sets Delivery/Readiness yet.
6. tools/docs/status_log.py verify() is 81 lines (over 50); one-off script,
   acceptable, but splitting it would make the proof easier to read.
7. The old README's Operating model, Test infrastructure and design-document
   table were dropped rather than moved; their content is in
   docs/Architecture.md, Replication.md, Security.md, Journal-storage.md and
   docs/Index.md, so nothing normative is lost. Fine for an index README.
Verdict: PASS
```

## What the merge with main must do (required, not a finding against the branch)

Main moved after the branch's merge base `83a79eb`: `95ae975` (i55) and
`17cac4b` (z45) changed README.md's Current status, and `git merge` conflicts
on README.md only. The merge must:

1. Keep the branch's lean README.md. Do not take main's status lines into it.
2. Move main's three README changes into the status log, as history, not into
   the lean README:
   - the new i55 entry "Write cost measured in all four dimensions (task i55 ...)";
   - the new z45 entry "W1 authenticated first-start formation (task z45 ...)";
   - the edited zz4 entry ("It never reported SERVING (superseded by z45's
     authenticated formation, above)").
   Cleanest way that keeps `status_log.py verify` meaningful: rerun the move
   against main's README, i.e. set `SOURCE_REV` to `17cac4b` (or the merge's
   main parent) and shift the part line ranges (+14 lines after old line 27,
   +2 more after old line 36, so +16 from part 02 on; the zz4 line is
   replaced in place), regenerate the parts and Code-tour with
   `status_log.py move`, and confirm `verify` passes (178 entries). Appending
   by hand to 01-recent-entries.md would make `verify` fail against 0bbb681c.
3. Update the README status paragraph by replacing text, since z45 is a
   distributed-core milestone: add the authenticated first-start formation
   (W1, z45) to the off-by-default list. Still true and unchanged: no
   distributed part runs in the default daemon, nothing on the lab.
4. Re-baseline tools/docs/oversized-docs.txt to merged main's counts
   (docs/spec/Normal-format.md 1217, docs/spec/Replication-protocol.md 2126).
   This raises two counts once, which the file's own header forbids, so record
   it in the merge commit as the baseline taken at merge (the list was made
   from 83a79eb, before i55/z45 grew those specs).
5. Run `python3 tools/docs/doc_index.py write` (Index goes stale after the
   merge: size classes changed) and then all four checks plus the unittests.
6. Add the CI step from docs/Test-automation.md (see non-blocking item 2 about
   the workflow triggers).

Other in-flight branches (f55, 655, 755, e55, i55-follow-ups, z45-follow-ups)
must drop their README additions when they merge main, and any of them that
grows one of the 12 oversized specs will fail `check_doc_size.py` until that
doc is split (task v55) or the list is re-baselined.
