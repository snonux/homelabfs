```text
Review round 1 for task a55
Branch: origin/claude/worker-card-task-vyp1va (head 29b6898) against origin/main (7f54420 merge base)
Host: vm (uname -n), cloud session: no `ask` CLI and no crap-check script (neither counts as a blocker)

Scope note: the prompt's branch name was a scratchpad file path; the task branch
used is claude/worker-card-task-vyp1va (task a55 per the header). It holds four
commits: bfbd56c and db9f8fa (W0 fill r3 and window r3 evidence, merged from
origin/a55-w0-fill-r3 by 96521b0) and the worker's code commit 29b6898
(dry runs pass on the state the previous apply left; W3 second copy; W5b
enp0s5f0 check). No Go file changed, so there were no Go, -race or 9p-package runs.

Checks run:
- Read AGENTS.md, docs/Direction.md, the NFS7 plan header/§6 W3 lines,
  docs/lab/NFS7-r3-fixes.md, docs/lab/results/20261218-nfs7-r3/README.md (window table).
- tools/lab: python3 -B -m unittest discover -p 'test_*.py' -> Ran 973, FAILED
  (failures=2, skipped=29). The 2 failures are test_nfs_scripts.HungServer
  test_nfs_cost and test_run_base_under_home_is_refused ("FAIL ss missing").
  Both also fail on origin/main in this container, so they come from the
  environment. The 29 skips include shellcheck, which this container lacks,
  so the shellcheck checks were not run.
- Targeted runs: test_nfs7_stepdry, test_nfs7_window.W3Copy,
  test_nfs7_blockers.LanPin -> 24 tests OK.
- Red first: the branch tests run against origin/main's nfs7-{serve,client,
  window,rocky}.sh -> 9 failures (test_w4/w5b/w6/w7/w8 stepdry, W3Copy x3,
  LanPin.test_w5b_network1_mac_on_more_than_one_interface). This matches the
  annotation.
- Mutants (10). Killed 7: M2 volume_init --apply skips SHA; M3 w3_copy drops
  the conf_sha check; M4 need_holder --apply without holder; M5 stop --g8
  --apply without dead-man; M7 ns_up --apply skips run_base_ok/py SHA;
  M8 w3_copy overwrites a differing copy; M9 w3_copy skips the copy on apply.
  Survived 3: M1, M6, M10 (see NON-BLOCKING).
- No test def removed (git diff origin/main...HEAD | grep '^-\s*def test_' -> 0).
- bash -n client/rocky/window, sh -n serve: OK.
- Doc checks: doc_index.py check OK; check_doc_size OK (plan at 600 lines,
  39404 B); check_readme_size OK (107 lines); check_links --live OK;
  tools/docs unittest OK.
- Claims checked: the f0 -> enp0s5 rename reasoning matches r3 W1b.log line 51
  (systemd 252, no NamePolicy=keep). The W3 copy SHA matches W0's conf_sha
  (test_w3_takes_the_second_copy against r3's recorded copy). The r3 README
  end state reports no forced stop, Rocky never ran with the three guests,
  and iom/sink/f0 were untouched. Default path: new behaviour only changes
  dry runs (APPLY=0); with --apply every check runs as before, and M2/M4/M5/M7
  show tests cover that. No Takeover, v1/E2 golden or format files changed.

BLOCKING: none

NON-BLOCKING:
1. tools/lab/nfs7-rocky.sh:437: the new "or on enp0s5" clause
   ([ "$nic" = "$LAN_IF" ]) has no test (mutant M1 survives). The commit and
   NFS7-r3-fixes.md claim it as new fail-closed behaviour. lan_facts/MAC
   checks probably already fail first in that case, so the clause may be
   unreachable. Either add a test or call it defensive in the doc.
2. tools/lab/nfs7-serve.sh:221-226: `start --apply` with no config.json must
   still fail ("no volume ... (volume-init first)"). No test covers it
   (mutant M6, which takes the dry branch on apply, survives). The gap
   already exists on origin/main (deleting the check there also passes
   Serve), but the guard now sits inside a new conditional. A one-line
   Serve test would pin it.
3. tools/lab/nfs7-client.sh:213: in a dry run with no holder, umount should
   print the umount it would do. No test asserts this (mutant M10 survives:
   with it, the dry run says "not mounted" and returns early). test_w6/w7/w8
   could check for '+ in_ns timeout 60 umount'.
4. nfs7-client.sh ns_up: the dry run now skips run_base_ok completely,
   including the path check (RUNDIR under /var/tmp or /run, mode 0700) that
   it could still run when the directory already exists (W7/W8 after W6's
   staging). Suggestion: run it when "$RUNDIR" exists, and print it otherwise.
5. docs/Index.md / tools/docs/doc_index.py: the plan's line still says "(not
   run)", but W1-W3 were applied in r3. Not a size or index failure, just
   stale wording.
6. docs/lab/NFS7-r3-fixes.md, W5b section: "network1 is enp0s5f1" is derived
   (fixtures NIC_IF, "derived"), not observed. W5b has never run. The commit's
   Gaps section says so, but the doc does not.
7. Doc sizes: NFS7-window-plan.md is at exactly 600 lines (limit 600), with
   no room for the next round's status line. NFS7-r3-fixes.md is 79 lines,
   and Test-automation.md is 544 lines and 35758 B. All checks pass.
8. shellcheck did not run here (not installed). The worker reports the same
   finding count as the base.

Verdict: PASS
```
