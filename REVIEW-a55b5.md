```text
Review round 7 for task a55 (B5: W0 and the keep directory)
Branch: origin/claude/worker-card-task-vyp1va, commits da3031c + 0afaf2e on top of
88b4970 (fill r4 W0, origin/a55-w0-fill-r4). Host: vm (cloud). No `ask` CLI, no
crap-check script; neither counts as a blocker. Nothing ran against f3 or Rocky.

Checks run:
- tools/lab full suite (python3 -B -m unittest discover -p 'test_*.py'):
  Ran 991, FAILED (failures=2, errors=1, skipped=28).
  - nfs-cost x2 ("FAIL ss missing"): these also fail on origin/main in this
    container.
  - ERROR test_nfs7_tools.Static.test_parse_and_lint (tool='nfs7-window.sh'):
    shellcheck 0.12.0 flags SC2337 at nfs7-window.sh:784, a line added by
    da3031c. The same test passes on 88b4970 and on origin/main with this
    shellcheck (Ran 3, OK). See BLOCKING 1.
- shellcheck -x nfs7-*.sh (0.12.0, pip shellcheck-py):
  - branch: window 1 (SC2337 line 784), client/net/rehearse/rocky/serve 0;
  - 88b4970 and origin/main: all 0.
  The worker's "same count as base" used 0.9.0, which has no SC2337.
- Doc checks: doc_index.py check OK; check_doc_size OK (plan 600 lines,
  r3-fixes 128); check_readme_size OK; check_links --live OK; tools/docs
  unittest OK.
- Red first: test_nfs7_keep against 88b4970's nfs7-window.sh gives 13 failures
  and 2 errors out of 18. test_r4_keep_with_r3_only_passes fails with
  "(1, 'W0: an hfs-nfs7-* directory exists that no record explains\n') != (0, '')".
  That is r4's exact STOP (docs/lab/results/20261218-nfs7-r4/W0.log:2).
- r4's recorded snapshot passes (test_r4_keep_with_r3_only_passes OK on the
  branch). The fixture is r4's real f3.txt and rocky.txt plus keep sections
  parsed from r4-rechecks.txt. The f3 net.journal lines are recorded verbatim
  and end in rollback-conf, rollback-switch rc=0. Rocky's rocky.journal is
  built because its content was not recorded; its size matches the recorded
  416 B.
- Mutants (worktree .wt/mut; run with test_nfs7_keep + test_nfs7_fixtures):
  - Your four, all KILLED:
    - accept an unfinished journal (no undo check) is caught by
      test_unfinished_journal_stops and test_rocky_net_change_not_rolled_back;
    - accept an unknown name (no evidence) is caught by
      test_unknown_run_name_stops;
    - accept the current RUN is caught by test_current_run_stops;
    - accept a stray file is caught by test_stray_file_stops, both the X entry
      and the alien F file.
  - Also KILLED:
    - open intent accepted;
    - rc!=0 accepted;
    - missing journal accepted;
    - Rocky keep check skipped.
  - SURVIVED:
    - K9: run-dirs exclusion made a substring match (grep -vq hfs-nfs7-keep)
      in keep_ok, in KEEP_LS, or in both;
    - K12: undo accepted anywhere in the journal instead of after the last
      apply;
    - K11: pinned steps ignored;
    - K13: "file outside a run directory" dropped;
    - K14: RUN_RE dropped.
    K13 and K14 are redundant with other checks; K11 is extra to the brief.
- Correct behaviour where tests were missing, shown by hand on the branch
  code:
  - keep/r3 journal re-applying switch-apply after its rollback stops W0
    ("switch-apply not undone");
  - run dirs = /var/tmp/hfs-nfs7-keep.old stops W0.
- Rocky keep read: KEEP_LS uses only echo, ls -d, grep, [ ], a for loop over
  globs and sed without -i, so it is read-only (same on f3 under doas -n
  /bin/sh). It fails closed:
  - ssh or remote shell failure gives a pipeline rc != 0, so
    "STOP W0: the Rocky read failed" (nfs7-window.sh:834);
  - a missing "run dirs" or "keep" section stops W0
    (test_missing_listing_stops);
  - a journal that cannot be read gives "empty"/"no rocky.journal";
  - unreadable evidence (no git checkout) gives "git ls-files failed"
    (test_unreadable_evidence_fails_closed).
  It has never run on the real Rocky (the worker notes this; first in fill r5).
- W3 copy and W9 with keep/<older run>:
  - w3_copy reads only keep/$RUN (doas -n cat);
  - nfs7-net.sh and nfs7-rocky.sh write only $KEEP_BASE/$RUN;
  - every tool validates RUN against ^nfs7-[0-9]{8}-r[0-9]{1,3}$, so RUN can
    never be "keep";
  - serve's rm -rf is limited to $VOL under /var/tmp/hfs-nfs7-$RUN;
  - KeepIsNeverCleaned shows net (switch-apply, nic-apply, rollback
    --pin-clear) and rocky (prep-packages, prep-net, rollback --packages)
    leave keep/r3 byte-identical, and that no tool has an rm on KEEP.
  Neither W3 nor W9 touches the older run.

BLOCKING:
1. tools/lab/nfs7-window.sh:784 can fail open, and this line breaks the lint
   test.
   The line is `if snap_section "$1" 'run dirs' | grep -vqx /var/tmp/hfs-nfs7-keep`
   under `set -o pipefail` (line 47). grep -q exits at its first match. If awk
   is still writing, it dies of SIGPIPE, pipefail turns the pipeline into a
   failure, and the `if` then reports "no foreign directory".
   How to see it:
   - Build a snapshot whose "run dirs" section is one foreign directory
     followed by 3000 keep lines (more than 64 KiB).
   - Run `snap_section f 'run dirs' | grep -vqx …` in a loop.
   - It MISSED the foreign directory 4 out of 10 times.
   With a realistic size (200 distinct directories, 7 KiB) it was caught
   20 out of 20 times, so this is a race on large listings only.
   shellcheck 0.12 reports it as SC2337, and that turns
   Static.test_parse_and_lint red for nfs7-window.sh, which passes on base.
   Fix: grep -vqx /var/tmp/hfs-nfs7-keep <<<"$(snap_section "$1" 'run dirs')",
   the form w0_checks already uses.
2. Check 1 of this round ("excludes ONLY hfs-nfs7-keep itself") is untested.
   Mutant K9 (a substring match in keep_ok and/or KEEP_LS) passes every test.
   The code is right: -x is used in both places, and a run dirs entry of
   /var/tmp/hfs-nfs7-keep.old stops W0 by hand.
   Add to test_other_run_dir_stops a name that contains "keep", such as
   hfs-nfs7-keep.old or hfs-nfs7-keep2. Also add it to
   KeepListing.test_marks_what_is_not_a_run_directory, so the real KEEP_LS
   listing is covered.
3. One kind of unfinished journal is still accepted by a surviving mutant
   (K12, a variant of your "accept an unfinished journal" mutant).
   A journal that applies again after its rollback, for example switch-apply,
   rollback-switch, then switch-apply rc=0, is unfinished: it does not end in a
   completed rollback. The real code stops it ("switch-apply not undone"), but
   the mutant that accepts an undo anywhere in the journal passes every test.
   test_unfinished_journal_stops only removes the rollback. Add a re-apply
   case.

NON-BLOCKING:
1. K11: the "state.json with no pinned step" rule has no test. Add one test
   with a pinned outcome in a temp evidence folder.
2. K13 (F/J entries outside a run directory) and K14 (RUN_RE) are defensive;
   other checks already catch them. They are fine to keep, but they are
   untested.
3. The evidence check reads plan.json and state.json from the working tree,
   not from HEAD. "Committed" therefore means tracked, possibly with local
   edits. The worker names this gap; for a stricter check, read the files
   with `git show HEAD:<path>`.
4. KEEP_LS: if the keep directory cannot be read, the globs do not expand and
   keep looks empty, so W0 passes. This cannot happen as root (doas on f3,
   root@ on Rocky), but a `[ -r "$k" ] && [ -x "$k" ] || echo "X ."` guard
   would make it fail closed.
5. Rocky's journal is judged by the §9 rule (W1's changes are kept), not
   "ends in a rollback or cleanup". r3's Rocky journal ends with lan-conn.
   The doc records this, and it matches plan §9.
6. W9 is not run through the driver with an older keep present. The tools
   are covered (KeepIsNeverCleaned); test_nfs7_stepdry could plant keep/r3 in
   its fake f3 and Rocky roots and assert the tree is unchanged after W9's
   dry run and rollback.
7. Doc sizes: NFS7-window-plan.md is at exactly the 600-line limit;
   NFS7-r3-fixes.md is 128 lines. All doc checks pass.

Verdict: BLOCKED
```

```text
Review round 7, re-check of the three blockers only (fix 7b3f1e44 on
claude/worker-card-task-vyp1va). Checked in a worktree at 7b3f1e44; no long
suite (it runs locally).

Checks run:
- shellcheck -x nfs7-window.sh (0.12.0): clean, rc 0.
- python3 -B -m unittest test_nfs7_keep test_nfs7_tools.Static:
  Ran 22, OK (test_nfs7_keep now has 19 tests).
- Large-listing probe (one foreign dir followed by 3000 keep lines,
  over 64 KiB):
  - keep_ok gave rc=1 in 50 out of 50 runs, with "W0: an hfs-nfs7-*
    directory exists on f3 that no record explains";
  - before the fix it was missed in 4 out of 10 runs.
- Mutants:
  - K9a, keep_ok substring match: KILLED (test_other_run_dir_stops,
    f3 and rocky);
  - K9b, KEEP_LS substring match: KILLED
    (test_marks_what_is_not_a_run_directory);
  - K9c, both: KILLED;
  - K12, undo anywhere in the journal: KILLED
    (test_reapplied_after_rollback_stops).

BLOCKING:
1. Fixed. keep_ok reads a here-string, and the race and SC2337 are gone.
   The Static lint test passes.
2. Fixed. hfs-nfs7-keep.old and hfs-nfs7-keep2 stop W0 on f3 and Rocky, and
   KEEP_LS lists hfs-nfs7-keep.old as a run dir.
3. Fixed. A re-apply after rollback stops W0.
No new blocking items.

NON-BLOCKING: round 7's notes 1-7 stand; they were not re-checked.

Verdict: PASS
```
