# Review round 1 for task z55

Reviewed: `origin/claude/homelabfs-docs-tooling-dlpuy2` (6839659) against
`origin/main` (88d2193, also the merge base). Host: `vm` (cloud container).
No `ask` CLI and no `crap-check.sh` in the cloud: neither was run, and
neither counts as a blocker (the change is Python, not Go).

```text
Review round 1 for task z55
Checks run:
- git diff origin/main...origin/claude/homelabfs-docs-tooling-dlpuy2: 5 files
  (AGENTS.md, docs/Test-automation.md, tools/docs/check_doc_size.py,
  oversized-docs.txt, test_docs_checks.py). In scope.
- check_readme_size.py OK; check_doc_size.py OK (133 live docs, 5 listed,
  largest other doc 40639 bytes); doc_index.py check OK;
  check_links.py --live OK (133 files).
- cd tools/docs && python3 -m unittest: 56 tests OK as root; 56 OK
  (skipped=1) as nobody. The skip is the existing unsafe-owner test, which
  needs another user's work tree; it is not from z55.
- No lost tests: all 40 test names in test_docs_checks.py at the merge base
  are still there, and 7 are new. test_check_readme_size.py is unchanged.
- Measured myself: the largest live doc under 600 lines is
  docs/spec/Emergency-format/02-control-loss-checkpoint-objects.md at
  40639 bytes, so the headroom to 49152 is 8513 bytes, as claimed. Only the
  5 listed docs are over a limit. Their recorded bytes match main
  byte for byte (Storage-core 104617, Normal-format 88933,
  Replication-protocol 141843, Simulation 143059, Takeover 331682).
- The worker's proof by hand, repeated: 184 bytes appended to one
  Takeover.md table row fails ("grew to 331866 bytes (recorded 331682)");
  a "+0 lines / +500 bytes" margin line makes it pass.
- AGENTS.md diff: only the "Live docs over 600 lines" bullet of the
  documentation rule changed. No hard safety rule was touched.
- Mutants (13 run on check_doc_size.py, against test_docs_checks), 11
  killed: byte limit ignored for unlisted docs; byte growth unchecked; the
  byte margin applied to lines; growth off by one; the byte margin cap
  removed; duplicate margin allowed; duplicate entry allowed; byte shrink
  unchecked; orphan margin unchecked; date made optional; "remove when
  within limits" changed from and to or. 2 survived: MAX_BYTES = 64 KiB,
  and measure() dropping an unterminated last line (see NON-BLOCKING).
- Bypass attempts on read_exemptions/problems. Rejected (ValueError or a
  FAIL): margin with no date; "+-1" or "-1"; negative entry; two margins
  for one doc; +11 lines or +2049 bytes; two entries for one doc; "#" in a
  reason; a margin spelled "./a.md" for a listed "a.md" (orphan margin
  fails); renamed doc (new path unlisted fails, old line "not a live doc"
  fails, a margin on the old path fails). Accepted and correct: a path with
  spaces; CRLF endings; zero-padded numbers (still capped after int()).
  Accepted but unchecked: the date "2026-99-99".
- Functions under 50 lines (longest: problems at 35 lines). Docstrings and
  comments match the code.
- Red first: the commit records the new DocSizeTests failing with
  AttributeError (no MAX_BYTES) before the change. That is a weak red. The
  killed mutants above show the tests check behaviour.
- In-flight branches, each merged with the z55 tip (git merge-tree) and
  with main, then the size check run on the merged tree:
  - 055-review-1: Replication-protocol.md becomes 2265 lines / 150130 bytes
    (+139 / +8287). It fails already on main (lines), and with z55 also on
    bytes.
  - 155-review-1 (and claude/daemon-config-w1-options-h10hh9):
    Replication-protocol.md becomes 2212 / 147264 (+86 / +5421). Same result.
  - 755-review-1, f55-review-1, e55-review-1: none of the 5 listed docs
    change. Their merged trees fail the same way under main's checker and
    under z55's (conflicts in doc_index.py, README and Index.md on stale
    bases, missing summary blocks). z55 adds no failure.
  - l55, g55: no branch on origin, so not measured.
  So z55 breaks no in-flight branch that passes today. 055 and 155 fail on
  lines today, and their growth is far over the margin cap.
  A branch that legitimately grows a listed spec must:
  1. If the growth is at most +10 lines and +2048 bytes over the recorded
     counts, add one line
     "margin PATH: +N lines / +M bytes, reason, YYYY-MM-DD" (no "#" in the
     reason).
  2. Otherwise, split the doc first (split_doc.py, v55), or put the new
     text into a new doc or part under 600 lines and 48 KiB with an
     Index.md line, and link it from the doc.
  3. Never raise a recorded count.
- go test / -race: not applicable (no Go changed).
BLOCKING: none
NON-BLOCKING:
- Shrink-only of oversized-docs.txt is not enforced by CI: a PR that raises
  a recorded count, or adds a new doc line, passes check_doc_size.py. Only
  review catches it, as before z55 for lines. A CI step that compares each
  entry with the merge base (git show $BASE:tools/docs/oversized-docs.txt)
  would close this. The same holds for re-raising a margin after the
  counts are raised.
- The 48 KiB value is not pinned: the tests use size.MAX_BYTES
  symbolically, so MAX_BYTES = 64 * 1024 survives. Assert
  size.MAX_BYTES == 49152 once, as check_readme_size's tests do for 12288.
- measure() counting an unterminated last line has no test (the mutant
  "lines += 0" survives). The behaviour equals the old count_lines.
- The margin date is format-checked only; "2026-99-99" passes. Consider
  datetime.date.fromisoformat.
- split_doc.py verify checks parts against 600 lines only. A v55 split of
  Takeover.md can pass verify and then fail CI on bytes. Takeover sections
  "Promotion, partner replacement and returning owner" (54091 bytes) and
  "Crash-transition controller addendum (RC02)" (65239 bytes) are over
  48 KiB on their own. Both are also over 600 lines, so they need a split
  below ## anyway. Add a byte check to verify().
Verdict: PASS
```
