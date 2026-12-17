```text
Review round 1 for task v55 (round 2 of the doc splits)
Branch: claude/worker-card-task-mmha53 at 61b6de2, base origin/main 524bb2a
  (merge base 3f20c935; main since then only touched Progress-report.md and
  Test-automation.md; git merge-tree: clean). Reviewed on host: vm.
Checks run:
- No `ask` CLI and no crap-check script in the cloud (not blockers). No Go,
  shell or golden/testdata file changed (git diff --name-only: only *.md and
  tools/docs/), so card items 2, 5 and 6 are covered by the Python tests;
  go test is not applicable.
- cd tools/docs && python3 -m unittest: 62 tests OK. No test at the merge
  base is gone (6 added, 0 removed); test_split_parts_are_listed_under_
  their_doc was changed on purpose for the one-line-per-folder format.
- check_doc_size.py: OK (1 listed doc, 0 margins); --base origin/main: OK.
  doc_index.py check: OK (169 lines, 16051 bytes). check_links.py --live: OK
  (162 files). check_readme_size.py: OK (107 lines, 5462 bytes).
- split_doc.py verify: OK for Takeover (11 kept + 4368 moved = 4379, 10
  parts), Replication-protocol (24 + 2101 = 2125, 5), Simulation (13 + 2049 =
  2062, 5), Normal-format (17 + 1200 = 1217, 3).
- Own lossless check (independent script): title + kept text + every part's
  moved text, concatenated, against `git show 3f20c935:<doc>`: equal line
  counts for all four; every differing line differs only inside a link
  target (Takeover 155, Replication-protocol 51, Simulation 39, Normal-format
  35 link-only lines; 0 other differences).
- Own anchor check: all 150 `Takeover.md#`, `Replication-protocol.md#`,
  `Simulation.md#`, `Normal-format.md#` citations in tracked files (146 in
  docs/, 4 in spec/) resolve to an <a id> in the index's section map. No Go
  code reads these docs; Go comments cite section names (still present) or
  old line numbers (mapped by the Parts tables' "Old lines" column).
- Parts sizes: largest Takeover part 552 lines / 43946 bytes; all parts and
  indexes under 600 lines and 48 KiB. Takeover margin line removed; the four
  entries removed from oversized-docs.txt (only Storage-core.md remains,
  left alone as the task says).
- Takeover summary block vs text (AGENTS.md, safety spec): the summary's
  topics (recovery unit, state machine, R17, fr3, RC04 accept-loss, RC02,
  RC01, v1 appendix) match the ## headings of the ten parts, and it states
  it is not normative. Spec text is byte-identical, so the NFS "Cache domain
  rule" against Takeover's proof obligations is unchanged; the RC01 reader/
  cache row (the old margin's sentence) is in 08-rc01-close-and-notes.md:120
  and its link to NFS-guest-path.md#cache-domain-rule resolves.
- check_doc_size.py --base with fake commits (scratch worktree):
  raised count -> FAIL "lines raised from 1415 to 1416 against the base";
  raised margin (+100 -> +101 bytes) -> FAIL; new entry -> FAIL "not listed
  at the base"; doc grown by 5 lines with its count raised to match: passes
  WITHOUT --base, FAILS with --base (exit 1) - the case the follow-up was for;
  new 700-line doc listed with its true counts: passes without, fails with
  --base; unreadable rev -> FAIL exit 1.
- Mutants (8 tried, 7 killed): count `>` -> `>=` killed; drop
  date.fromisoformat killed; skip new-entry check killed; skip margin check
  killed; drop index size check in verify killed; drop part byte check
  killed; parts_line span always one class killed. SURVIVED: main() ignoring
  --base (no test calls main with --base; see NON-BLOCKING).
- Direction item 4 / off by default: no runtime wiring touched.
BLOCKING: none
NON-BLOCKING:
- CI workflow not pushed (token lacks workflow scope). The orchestrator
  must apply to .github/workflows/docs.yml at merge: actions/checkout@v4
  with `fetch-depth: 0` (without it the merge base / event.before is not in
  the clone and --base fails with "cannot read ... at that commit"), and run
  `check_doc_size.py ${base:+--base "$base"}` with base = `git merge-base
  HEAD origin/${{ github.base_ref }}` on pull_request, else
  `${{ github.event.before }}` when `git cat-file -e` finds it. Until then
  docs/Test-automation.md:446 ("CI passes the merge base ...") is not true;
  apply the workflow in the same merge or reword that sentence.
- With the intended `${base:+...}` form the base check is silently skipped
  on a push whose `before` is missing (new branch, force-push). Consider
  printing a notice in that case.
- Mutant "main ignores --base" survives: add a test that calls
  main(["--base", REV]) against a temporary git repo (or mocks file_at), so
  the wiring of --base into main is pinned, not only base_problems.
- A margin absent at the base is allowed (by design, within the caps), so a
  margin can be removed in one change and re-added in the next. Acceptable
  under AGENTS.md's "small stated margin", noted only.
- internal/viewcontrol/README.md (955 lines, 63782 bytes) was NOT split.
  That is correct under the task's item (3): it is frozen 9p material, marked
  frozen in its first lines and listed under History in docs/Index.md, and it
  was never in oversized-docs.txt. The worker should have said so in a commit
  or report; none of the five commits mentions it.
- Old line citations (e.g. Takeover.md:143-153 in
  internal/recovery/selection/schedule_test.go, Normal-format.md:76-77 inside
  Takeover part 02) now need the Parts table to locate; acknowledged in the
  commits' Gaps. Kept text says "The v1 appendix below", which is now part 9;
  harmless because the text is byte-identical by rule.
- Doc sizes (never blocking): all within limits; docs/Index.md 169/200 lines,
  16051/24576 bytes.
Verdict: PASS
```
