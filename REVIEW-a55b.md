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

```text
Review round 2 for task a55b (branch claude/worker-card-task-vyp1va, 072225e)
Host: vm (uname -n), cloud container; no `ask` CLI, no crap-check (not blockers).
New commits: a75e4c5 (W1b dry-run projection, round-1 fixes), 072225e
(fixtures from W0's recording, phases A/B/C, whole-window dry run).
Still merges cleanly onto origin/main (git merge-tree rc 0). No Go code
changed.

Checks run:
- tools/lab discover: 941 tests, 2 failures, 28 skipped. The 2 failures are
  test_nfs_scripts nfs-cost "ss missing", which fail the same way at the
  merge base (round 1).
- shellcheck 0.12.0 (pip shellcheck-py) on tools/lab/nfs7-*.sh, at base
  611ec1c and at 072225e: the same single SC1091 note (nfs7-rehearse.sh),
  so no new finding. test_nfs7_tools, test_nfs7_rehearse,
  test_rocky_iormesh_check, test_vms_sh with shellcheck present: 131 OK,
  1 skipped.
- Doc checks on the task commit: check_doc_size OK, check_readme_size OK,
  doc_index check OK, check_links --live OK, tools/docs unit tests OK.
  NFS7-window-plan.md is at 600 lines (limit) and NFS7-lan-pin.md at 134.
  On this review branch, doc_index fails only because of REVIEW-a55b.md
  itself (a review artifact, not task content).
- W1b dry run on recorded phase A (plan, preflight, W0/W1 passed):
  "dry run: admission projected as after stop-rocky (... W0's M0
  14252776896 + 12 GiB)", "+ vms.sh ... start-rocky", RESULT PASS W1b. No
  call that changes state. M0 equals the README's 13.27 GiB.
- Mutants, rerunning round 1 (tests: test_nfs7_blockers + test_nfs7_fixtures):
  all 7 killed, including the prune-count mutant that survived round 1.
  New mutants: 4 tried, 2 killed:
  KILLED   projected memory m0 + 13 GiB instead of + 12 GiB
  KILLED   dry run skips the projection (13 failing)
  SURVIVED project_stopped drops every vmm context, not only rocky's
  SURVIVED W5b-slots.txt appended (>>) again instead of overwritten
- Planted fixture edits against the recording (test_nfs7_fixtures), 4 of 4
  caught by Consistency.test_every_phase_against_the_recording:
  hfs-test1 Running in phase A; B3 returns 11G instead of Rocky's 12G;
  LAN_MAC ...:85; network1 at function 0 in phase C.

Round-1 BLOCKING: fixed. A W1b dry run with rocky under vmm passes. The
admission is judged on the stop's projection (rocky Stopped, its context
dropped, M0 + 12 GiB); other VMs, foreign VMs, daemons and swap are read
live. The messages are true ("Rocky is running and was not stopped"; the
apply timeout names the real state). Tests: W1bDryRun and WholeWindowDryRun.

Round-1 NON-BLOCKING: the prune-count mutant is now killed (new
Replication case). The slot_after comment is moved. W5b-slots.txt is
overwritten again, but no test pins it (mutant survives).

Observer requirement (fixtures from W0's recording): met for the window
driver. nfs7_fixtures.py derives A, B, B-guest and C from f3.txt,
rocky-alias.txt, zrepl-full-0737.txt and guids-0733.txt, with every edit
listed in EDITS and the unrecorded answers in NOT_RECORDED.
test_nfs7_window.py holds no hand-written host state (grep for vm list,
vmm, sysctl, nmcli, enp0s5, devices lines, zrepl: only command kinds and
fx.vary variations). The W0-W9 dry run walks A/B/C with read-only calls
only, and the consistency test fails on each contradiction planted above.

BLOCKING:
- tools/lab/test_nfs7_blockers.py:461-477 (LAN_FAKES), :236 and :246
  (SlotModel's CONF_REAL = T.CONF, T.vm_list()): hand-written Rocky and f3
  state is still in the window tests. The fake `nmcli` invents a connection
  UUID `0123-uuid`, but the recording has
  `enp0s5:7e548eda-d2b1-4766-8c8c-98e331ac0e30:802-3-ethernet:enp0s5`
  (W0-preflight/rocky-alias.txt:24). The fake `ip -o -4 addr show` / `-o
  link show` lines and `udevadm` output are made up rather than listed in
  NOT_RECORDED. rocky.conf and vm list come from test_nfs7_tools' own
  strings, not from f3.txt's rocky.conf / vm list sections. This
  contradicts the observer requirement and the 072225e commit message
  ("test_nfs7_window.py, test_nfs7_blockers.py: no hand-written host state
  left"). The worker's own Gaps paragraph admits it, so the claim is
  false. The guard test_nfs7_fixtures.NoHandWrittenHosts cannot see it:
  its markers (test_nfs7_fixtures.py, `markers = (...)`) contain no
  nmcli/ip/enp0s5/udevadm/rocky.conf marker. To see it: grep -n
  "0123-uuid\|T.CONF\|T.vm_list" tools/lab/test_nfs7_blockers.py.
  Fix: take LanPin's addr, MAC and connection (name, UUID, interface
  binding) from fx.rocky_a(), and SlotModel's rocky.conf and vm list from
  fx.f3_a(). Put the answers the recording lacks (`ip -o` forms,
  GENERAL.CON-UUID, udevadm) into NOT_RECORDED, made from recorded values.
  Add nmcli/udevadm/`link/ether`/`network0_` markers to NoHandWrittenHosts.

NON-BLOCKING:
- nfs7-window.sh project_stopped: no test has a stray non-rocky vmm context
  (for example a stale hfs-test0 context while vm list shows it Stopped).
  The mutant that drops every context survives, so a projection that hid
  such a context would pass. Add a W1bDryRun case.
- slot_line_ok: no test pins the overwrite of W5b-slots.txt (the mutant
  survives). For example, run slot_line_ok twice and assert one start's
  lines.
- WholeWindowDryRun enters the predecessors as passed rather than chaining
  real applies. That is stated in its docstring and acceptable for a
  dry-run walk.
- NFS7-window-plan.md sits at the 600-line limit; the next text goes to
  NFS7-lan-pin.md.

Verdict: BLOCKED
```
