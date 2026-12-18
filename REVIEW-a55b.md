```text
Review round 1 for task a55b (branch claude/worker-card-task-vyp1va, aa6dcbc)
Host: vm (uname -n), cloud container; no `ask` CLI and no crap-check script here
(neither counts as a blocker). The prompt named the branch by a broken
scratchpad path; the reviewed branch is origin/claude/worker-card-task-vyp1va
(the "claude/worker-card-task-vyp1va" of the round title). No task text was
passed with the prompt, so the criteria are the W0 blockers B1-B3 in
docs/lab/results/20261218-nfs7/README.md and the a55 commit message.
Base: merge base 611ec1c (on main); commits f3cbbdd (W0 fill), c19e881
(merge), aa6dcbc (B1-B3 fix). Merges cleanly onto origin/main 0887ace
(git merge-tree, rc 0).

Checks run:
- Read AGENTS.md, docs/Direction.md "Current direction", plan and lan-pin
  docs on disk. No Go, nfsfront or daemon code changed (shell + Python lab
  tools and docs only): go test/-race, frozen 9p packages and crap-check
  are not applicable. Direction item 4: no product wiring touched.
- python3 -B -m unittest test_nfs7_blockers test_nfs7_tools test_nfs7_window
  (tools/lab): 131 tests OK, 1 skipped (real-sshd HostKeyAlias test: no
  sshd in this container).
- python3 -B -m unittest discover -p 'test_*.py' (tools/lab): 929 tests,
  2 failures, 29 skipped. Both failures are test_nfs_scripts.HungServer
  nfs-cost ("FAIL ss missing"); they fail the same way at the merge base
  611ec1c (checked), so they are pre-existing and environment-caused.
  shellcheck is not installed here: lint not run.
- Doc checks: check_doc_size OK, check_readme_size OK (107 lines),
  doc_index.py check OK (173 lines), check_links --live OK (166 files),
  tools/docs unittests 62 OK.
- No test that existed at the base is gone: test_nfs7_tools/test_nfs7_window
  only adapt slot values (6 -> 5:1), zrepl fixtures and STEPS (+W1b).
- No v1/E2 golden or format changed; Takeover.md and takeover code untouched.
- REPL_PY run on the real W0 dumps: zrepl-0733 (planning) rc 1 "replication
  status fan-out-filesystems, not done"; zrepl-full-0737 and zrepl-recheck
  rc 0 (B3 fixed on the evidence).
- Mutants (7 tried, 6 killed):
  KILLED  drop -o HostKeyAlias=rocky from ROCKY (RockyHostKey)
  KILLED  W5b gate need=(W3) without W1b (Gate)
  KILLED  foreign_running never reports a VM (Iormesh, 4 failing)
  KILLED  lan-check skips the ID_NET_LINK_FILE check (LanPin)
  KILLED  stop_window skips rocky_lost (LostSsh)
  KILLED  W0 skips console_ok (Console)
  SURVIVED known_block's "exit status 1" == "dependent clones" count check
           replaced by False (Replication) - see NON-BLOCKING.
- Repro of the blocker below: a W.Hosts test with the running snapshot's
  vmm section set to `rocky`, state W0/W1 passed, `run --step W1b` (dry run).

BLOCKING:
- tools/lab/nfs7-window.sh:690 (w1b) with :265-269 (rocky_start): W1b's dry
  run can never pass while Rocky runs, so the documented procedure cannot
  reach W1b, W2 or any later step. In a dry run rocky_stop only prints
  "+ vms.sh --approved-action stop-rocky", so Rocky is still running. Then
  rocky_start's admission reads a snapshot whose `== vmm` section lists
  `rocky`. That is what the real f3 shows
  (docs/lab/results/20261218-nfs7/W0-preflight/f3.txt:17-18). admit_rocky
  refuses ("admission: vmm contexts exist: rocky"), retries for MEM_WAIT
  (300 s) and ends with "STOP: Rocky start not admitted after 300 s; Rocky
  stays stopped". That message is also false: Rocky is running. The result
  is RESULT STOP W1b, with state.json W1b=failed. The results README:114
  ("Each step first as a dry run, then with --apply; any STOP ends the
  window per §6") and the plan's dry-run-then-apply rule therefore end
  the window at W1b.
  How to see it: in tools/lab, take test_nfs7_blockers.LostSsh's setup.
  After h.world('running'), write W.snap(rocky='Running (53521)',
  vmm='rocky') to h.t/'snap' and h.t/'snap-running', and set state.json
  to {"W0":passed,"W1":passed}. Then h.main('run','--step','W1b') prints
  "admission: vmm contexts exist: rocky" and "RESULT STOP W1b", with rc 1.
  The shipped tests miss this because the fake running snapshot has an
  empty vmm section (tools/lab/test_nfs7_window.py:610,
  snap(rocky='Running (42)')).
  Fix: in W1b's dry run, do not evaluate the start admission against the
  live snapshot, or evaluate it as the stop would leave it (for example
  W0's recorded M0 with Rocky's context dropped). Print the intended
  commands instead, and add a test whose running snapshot lists `rocky`
  under vmm.

NON-BLOCKING:
- nfs7-window.sh:582: a mutant that removes the check of the known prune
  error's "exit status 1" count against its "dependent clones" count
  survives. Add a Replication case with an `), (@snap: zfs exited with
  error: exit status 1` line and no matching dependent-clones stderr line;
  it must fail.
- nfs7-window.sh:789-794: the old "# slot_after: ..." comment now sits
  above slot_line_ok's own comment; move it to slot_after. Line 798 now
  appends (>>) to W5b-slots.txt where the old code overwrote it, so a
  rerun of W5b mixes two starts in one file.
- The real-sshd proof of B2 (RockyHostKey.test_real_ssh_accepts_only_the_pinned_key)
  was skipped here (no sshd); only the static option check ran and killed
  the mutant. The worker's commit records it as red-then-green on their host.
- docs/lab/results/20261218-nfs7/plan.json keeps "expect_slot":5 (the old
  r1 fill); correct as history, since the README says a fresh fill is
  needed.
- docs/lab/NFS7-window-plan.md is at 600 lines exactly (37894 -> 38622
  bytes). This is within the 600-line / 48 KiB limit and the checks pass,
  but the next addition must move text into NFS7-lan-pin.md.
- The lan-pin is not part of rollback_all (manual lan-unpin, "no automatic
  unpin"). That is a recorded decision; the reviewer agrees it is the
  safer default.

Verdict: BLOCKED
```
