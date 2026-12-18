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

```text
Review round 3 for task a55b (branch claude/worker-card-task-vyp1va, e61b49f + 5ef4079)
Host: vm (uname -n), cloud container; no `ask` CLI, no crap-check (not blockers).
No tool script changed this round (git diff 072225e..5ef4079 -- tools/lab/*.sh
is empty); only fixtures, tests and docs/Test-automation.md. Still merges
cleanly onto origin/main. The recording under docs/lab/results/20261218-nfs7/
has not changed since the W0 fill (f3cbbdd); the sections the new fixtures
read ("nm enp0s5 binding", "udev naming") were in that fill.

Checks run:
- tools/lab discover: 942 tests, 2 failures, 26 skipped. The 2 failures are
  nfs-cost "ss missing", which fail the same way at the merge base.
- shellcheck 0.12.0, run from tools/lab and from the repo root, at base
  611ec1c and at 5ef4079: identical findings (from tools/lab: one SC1091
  note).
- Doc checks on 5ef4079: check_doc_size, check_readme_size, doc_index check,
  check_links --live and the tools/docs unit tests all OK.
- Mutants: round-1 set 7/7 killed, round-2 additions 2/4 killed. The same
  two still survive: project_stopped dropping every vmm context, and
  W5b-slots.txt being appended to.

Round-2 BLOCKING, the four points the orchestrator asked to verify:
- LanPin: met. Address, MAC, connection name and UUID (7e548eda-...) and
  binding (interface enp0s5, no MAC) come from fx.lan(), which reads
  fx.rocky_a() and rocky-extra.txt; lan_host() writes them for the fakes.
- SlotModel: met. rocky.conf comes from fx.rocky_conf_file() (the
  recorded `sysrc -a`), vm list from fx.vm_list(phase), and the
  devices/options lines from fx.f3_a().
- NOT_RECORDED: met, with disclosed exceptions. Entries are built from
  recorded values (UUID, LAN address, MAC, nfs-utils version, the
  vm-hfslab block, plan.json). Entries with no recorded source are named
  in the commit: who, guest uname, nmdm, mountinfo /, the gssproxy line of
  the dnf listing, the dnf history ID, the rehearsal lines. The `ip -o`
  ifindexes (2:, 5:) are also derived rather than recorded.
- NoHandWrittenHosts: met. It has the nmcli, udevadm, link/ether and
  network0_ markers (and 30 more) and scans every test_nfs7_*.py plus
  test_nfs_scripts.py.

Independent grep: an AST scan of every string literal in the tools/lab tests
that touch the window, for vm list, sysrc/rocky.conf, nmcli, ip, udevadm,
zrepl, pfctl, sockstat, findmnt, free, sysctl, swapinfo and devices-line
text, each line checked against the recording, NOT_RECORDED/RECORDED_FORMS
and the tools' text. It found no unaccounted host output. Fault variations
remain; they are hand-made by nature and not recorded excerpts:
- test_nfs7_blockers.py:106 'Job: something_else' (a recorded zrepl dump
  with the push job renamed).
- test_nfs7_blockers.py:268 and test_nfs7_tools.py:191: a rocky.conf line
  `bhyve_options="-s 0:5:3,virtio-rnd"` / `"-s 5:3,virtio-rnd"` (slot named
  in bhyve_options).
- test_nfs7_blockers.py:298, :300: devices-line fragments
  `-s 0:6:0,virtio-net,tap1`, `-s 0:5:1,virtio-net,tap1 -s 0:5:1,fbuf`
  (wrong slot, duplicate).
- test_nfs7_blockers.py:229: a known_hosts line holding the throwaway
  sshd's generated key (not lab state).
- test_nfs7_tools.py:531, test_nfs7_rehearse.py:273,
  test_nfs7_window.py:450: the homelabfs daemon stub's ready/status JSON
  (our daemon's output, not a host's).
All other hits are commands, READ_ONLY regexes, NOT_RECORDED keys, expected
tool messages, docstrings or the scan's own probe. The hits in
test_prepared_lab_preflight, test_vms_sh, test_nfs_guard and
test_sheet_pass_lines are outside the window tests: not scanned and not
changed by a55.

Plants (in a copy of tools/lab; the tree was restored, git status clean):
- New hand-written host strings appended to test_nfs7_blockers.py and run
  through NoHandWrittenHosts: 13 tried, 6 caught (ip -br addr row, vm list
  row with "Running (", zrepl Job/Status, sockstat tcp4 row, pfctl
  "Status: Enabled", a network0_ conf line). 7 pass unseen: sysctl
  `kstat.zfs.misc.arcstats.size: 999\nhw.physmem: ...`; `free -m`
  `Mem: 11697 500 11108`; findmnt `/var/tmp/.../mnt-a 172.31.254.1:/ nfs
  rw,relatime,vers=3`; pfctl anchors `  hfs-nfs7\n  other-anchor`; a vm
  list row ending in `Stopped`; rocky.conf `memory="16G"\ncpu="8"`; a
  swapinfo row `/dev/ada0p3 2097152 512 2096640 0%`.
- Contradicting fixture edits in nfs7_fixtures.py, run with
  test_nfs7_fixtures + test_nfs7_blockers: 4 tried, 2 caught.
  SURVIVED fx.lan() 'uuid' -> '0123-uuid' (round 2's own finding,
          reintroduced inside the fixture module): every test passes.
  SURVIVED fx.rocky_conf_file() memory="12G" -> "16G": every test passes.
  CAUGHT   the NOT_RECORDED 'ip -o link show' MAC changed. Only LanPin
           fails (the tool's own MAC check); test_nfs7_fixtures alone
           passes.
  CAUGHT   fx.lan() binding by MAC already (LanPin fails).

BLOCKING:
- tools/lab/test_nfs7_fixtures.py:112 (Consistency) does not hold the
  round-3 fixtures against the recording: nfs7_fixtures.py lan() (:297),
  udev_lan() (:309), rocky_conf_file()/_c() (:318, :323), nft_chains()
  (:336) and the NOT_RECORDED values built in _not_recorded() (:367).
  A fixture edit that contradicts the recording therefore passes every
  test. To see it: in a copy, set 'uuid' in fx.lan() to '0123-uuid', or
  replace memory="12G" with memory="16G" in rocky_conf_file(); then
  `python3 -B -m unittest test_nfs7_fixtures test_nfs7_blockers` gives OK.
  The orchestrator's check "a contradicting fixture edit must fail" is not
  met for the fixtures this round added.
  Fix: a consistency case per helper, for example: lan()'s uuid/conn/if
  equal the rocky-alias.txt nmcli row and the addr section; bind_if and
  bind_mac equal rocky-extra.txt "nm enp0s5 binding"; rocky_conf_file()
  parsed back equals f3.txt's rocky.conf section; udev_lan() equals
  "udev naming"; each NOT_RECORDED value contains only recorded
  addresses/MACs/UUIDs/versions (or the plan's).
- tools/lab/test_nfs7_fixtures.py:178 (HOST_MARKERS) only sees literals that
  carry a listed marker. Hand-written output of sysctl (non-v_free_count
  keys), free -m, findmnt, pfctl anchors, vm list rows in state Stopped,
  rocky.conf lines without network0_/network1_, and swapinfo rows passes
  the guard (7 of the 13 plants above). The orchestrator named these
  commands, and its check "a new hand-written host string must fail" is
  not met for them. No such string is in the test files today (independent
  grep above), so this is a gap in the guard, not a leftover.
  Fix: add markers for those forms, for example 'arcstats', 'hw.physmem',
  'vm.stats.', 'Mem:', ':/ nfs', 'Stopped', '/dev/ada', a `^\w+="` conf
  line, anchor rows. Better, match the line shapes of each recorded
  section (vm list columns, `key: value` sysctl, `key="value"` conf).
  Add each plant above to PROBE.

NON-BLOCKING:
- Fault variations listed above (zrepl job rename, bhyve_options line,
  devices fragments) are written inline rather than through an fx helper;
  acceptable as fault inputs.
- The two round-2 survivors stand (stray non-rocky vmm context in the W1b
  projection; W5b-slots.txt overwrite untested).
- dnf_listing's gssproxy line ("0.8.4-6.el9", "108 k") and nfs-utils' "431 k"
  are invented sizes/versions. They are in NOT_RECORDED and disclosed.

Verdict: BLOCKED
```

```text
Review round 4 for task a55b (branch claude/worker-card-task-vyp1va, c53b8fe)
Host: vm (uname -n), cloud container. Scope per the observer: round-3
BLOCKING item 1 only. Item 2 (scan markers) is follow-up h65 and is not
raised. c53b8fe changes only tools/lab/nfs7_fixtures.py (the dnf
dependency version, the rehearsal brd) and test_nfs7_fixtures.py (new
HelperConsistency class); no script and no doc changed.

Checks run:
- tools/lab discover: 948 tests, 2 failures, 26 skipped. The 2 failures are
  nfs-cost "ss missing", which fail the same way at the merge base.
- Plants in a copy of tools/lab (the tree was restored; git status clean).
  HelperConsistency reads the recorded sections straight from the files
  (raw_section), not through fx, so a fixture edit cannot change what it is
  compared with.

Round-3 plants: both caught.
  CAUGHT lan() uuid '0123-uuid'            (test_lan, test_the_reviewers_plants_fail)
  CAUGHT rocky_conf_file() memory="16G"    (test_rocky_conf_file, ..._plants_fail)

My own plants, at least one per helper (test_nfs7_fixtures unless noted):
  lan()
    CAUGHT   conn name 'Wired connection 1'                  (test_lan)
    CAUGHT   mac 58:9c:fc:4c:38:85                           (test_lan, test_not_recorded_values)
    SURVIVED route_default 'default via 10.20.0.254 dev enp0s5 ...'
             It also passes test_nfs7_tools, test_nfs7_window and
             test_nfs7_blockers.
    SURVIVED ip '10.20.0.124' (the field is not used by any test or fake)
  udev_lan()
    CAUGHT   ID_PATH line dropped                            (test_udev_lan)
    CAUGHT   naming scheme rhel-9.0 -> rhel-9.2              (test_udev_lan)
  rocky_conf_file()
    CAUGHT   network0_mac line dropped                       (test_rocky_conf_file)
  nft_chains()
    CAUGHT   the mangle chain line dropped                   (test_nft_chains)
    CAUGHT   default priority 'filter + 5'                   (test_nft_chains)
  NOT_RECORDED
    CAUGHT   'ip -o -4 addr show' address 10.20.0.124/24     (test_not_recorded_values)
    CAUGHT   'ip -o link show' MAC ...:38:99                 (test_not_recorded_values)
    CAUGHT   'rpm -q nfs-utils' version 2.5.4-46.el9         (test_not_recorded_values)
    CAUGHT   'route hfsnfs' left on 172.31.253.0/24: not by the value check
             (that address is recorded), but by
             test_nfs7_window.Preflight.test_w0_checks [already in f3 routes]
    CAUGHT   'ip -o -4 addr show' interface enp0s6: not by test_nfs7_fixtures
             (interface names are not a checked kind), but by three LanPin
             tests in test_nfs7_blockers

BLOCKING:
- tools/lab/test_nfs7_fixtures.py:214 (lan_problems `want`) does not check
  lan()'s 'route_default' (nfs7_fixtures.py:306). That value feeds the fake
  `ip route show default` (test_nfs7_tools.py:346/375), which nfs7-rocky.sh
  prep-net reads (nfs7-rocky.sh:298). A lan() edit that contradicts
  rocky-alias.txt's route section passes every suite: set route_default to
  'default via 10.20.0.254 dev enp0s5 proto static metric 100' and
  `python3 -B -m unittest test_nfs7_fixtures test_nfs7_tools
  test_nfs7_window test_nfs7_blockers` gives OK. This is item 1's check "a
  contradicting edit in each helper must fail", not met for one lan()
  field.
  Fix (one line): add 'route_default':
  raw_section('rocky-alias.txt', 'route')[0].rstrip() to `want`. Also
  check 'ip' (== addr without the prefix), or drop the unused field.

NON-BLOCKING:
- value_problems knows four kinds (IPv4, MAC, UUID, el version), as the
  commit says. Interface names and route/network context in NOT_RECORDED
  are covered only through the behaviour tests (both plants above were
  caught there, not by the consistency test).
- lan()['ip'] is unused; check it or remove it (see above).

Verdict: BLOCKED (one missing field in lan_problems; everything else in
item 1 is met)
```

## Review round 5

```
Review round 5 for task a55b (NFS7 window tools)
Branch: claude/worker-card-task-vyp1va at 0bc298c0 (after W0 fill r2,
docs/lab/results/20261218-nfs7-r2). Scope: B4, R1, R2, W9, section 1 only.
Host: vm (cloud container). No `ask` CLI and no crap-check script here;
neither is a blocker.

Checks run:
- Full tools/lab suite on 0bc298c (copy from git archive): 955 tests,
  FAILED (failures=2, errors=1, skipped=25).
  - The 2 failures are the known ones, also failing at the merge base:
    test_nfs_scripts HungServer nfs-cost, "FAIL ss missing" (no `ss` in
    this container).
  - The error is test_fill_delta.CommittedFills.test_r33_to_r34...: `git
    rev-parse` fails because the archive copy is not a git repository.
    The same class in the git checkout: OK (3 tests, 1 skipped). This is
    an artefact of the copy, not a defect.
- shellcheck 0.12.0 on tools/lab/nfs7-*.sh, at base c53b8fe and at
  0bc298c: the same single finding at both (SC1091 info,
  nfs7-rehearse.sh:74). Nothing new.
- Doc checks in a worktree at 0bc298c, all OK:
  - check_doc_size: 171 live docs;
  - check_readme_size: 107 lines, 5462 bytes;
  - doc_index check: NFS7-r2-fixes.md is listed;
  - check_links --live;
  - tools/docs unittests: 62 OK.
- Plants and mutants in a copy (test_nfs7_blockers, test_nfs7_fixtures,
  test_nfs7_window, test_nfs7_tools):
    CAUGHT P1 B4: empty `who` treated as a user again (the old line
              `! grep -qv '^root ' <<<"$users"` restored).
              FAILED (failures=16, errors=2): B4Who, and the whole-window
              apply stops at W1b.
    CAUGHT P2 B4: `who` lines starting "root " dropped, so root on a tty
              passes. FAILED (failures=1): B4Who.test_a_login_stops.
    CAUGHT M3 rpcbind_off call removed from prep_packages.
              FAILED: test_prep_packages_disables_the_rpcbind_it_installs,
              ..._leaves_an_rpcbind_it_did_not_install.
    CAUGHT M4 no_portmapper always returns 0.
              FAILED: test_prep_packages_fails_if_port_111_listens (also
              test_parse_and_lint, unreachable code).
    SURVIVED M5 lan-check's port-111 check removed
              (nfs7-rocky.sh:430 -> `true`). All four modules OK.
    CAUGHT M6 console_ok counts the nmdm line again.
              FAILED: Console.test_nmdm_alone_is_no_console.
    CAUGHT M7 w9_readme returns $E/README.md.
              FAILED: test_w9_keeps_the_fill_readme,
              test_pinned_stop_rolls_nothing_back.
    CAUGHT M8 mark_pinned writes README.md again.
              FAILED: test_w9_keeps_the_fill_readme, plus an error in
              test_pinned_stop_rolls_nothing_back.

Findings per item:
- B4: met.
  - nfs7-window.sh:747-749 drops blank lines, and an empty `who` passes.
    Any remaining line STOPs with "someone is logged in on Rocky (who)".
    That covers root on a tty and any other user.
  - fx.who() reads r2's b4-who.txt and asserts the lone "0000000" od line
    before it returns ''. The whole-window fake (test_nfs7_window.py:606)
    and B4Who use it. The two refusal lines are in NOT_RECORDED, marked
    as not recorded.
  - P1 and P2 both fail, as required.
- R1: met. The claim is correct.
  - The claim: the client mount (vers=3, proto=tcp, port=32049,
    mountport=32049, mountproto=tcp, nolock) needs no local rpcbind.
    nfs7-client.sh:44-45 uses exactly these options on both mounts.
  - nfs(5), "Options for NFS versions 2 and 3 only": port= and mountport=
    fall back to "the ... port number advertised by the server's rpcbind
    service" only "if this option is not specified, or if the specified
    port value is 0". The page names mountport for "a firewall that
    blocks the rpcbind protocol".
  - nfs(5) is only implicit about the nonzero case, so I read mount.nfs in
    the nfs-utils 2.5.4 source (kernel.org tarball; Rocky's package is
    2.5.4):
    - utils/mount/network.c:620-624 nfs_probe_nfsport() and 666-670
      nfs_probe_mntport() return 1 at once when pm_vers, pm_prot and
      pm_port are all set. No GETPORT is sent, to the server or locally.
    - network.c:730-732 derives the MNT version from vers=3, so all three
      are set for both services.
    - stropts.c:317-338 nfs_verify_lock_option(): with "nolock" rightmost
      it returns before start_statd(), so no rpc.statd. That was the only
      client part that needs a local rpcbind.
    - Kernel side (from knowledge, not read here): with nolock the client
      does not start lockd, so nothing registers with the local rpcbind.
      Given ports mean no rpcbind lookup.
  - Disabling both rpcbind.socket and rpcbind.service is right, because
    socket activation would otherwise restart it.
  - The end state is in plan section 9's rpcbind row and in NFS7-r2-fixes.md
    R1. The rollback text names both cases: --packages removes rpcbind
    with the transaction, and without it rpcbind stays disabled.
  - If something enabled rpcbind again at boot, W1b's post-reboot
    lan-check would fail closed (nfs7-rocky.sh:430). That check is in the
    code, but no test covers it (M5, below).
- R2: met.
  - Plan section 8 and the lost-SSH STOP (nfs7-window.sh:1207-1211) name
    `ssh -L 5900:127.0.0.1:5900 f3`, a VNC client on localhost:5900, and
    that `vm console rocky` gives no login.
  - The read-only "== console" snapshot section (nfs7-window.sh:523) adds
    a `vnc <addr>` line from `sockstat -4l -p 5900`.
  - console_ok counts only `vnc 127.0.0.1:5900`. W0 and W1b STOP without
    it. r2's f3.txt:619 records "vnc 127.0.0.1:5900".
- W9: met. w9_readme writes W9-README.md, or W9-README.N.md if that file
  exists; existing files are never overwritten. mark_pinned writes
  PINNED.md. test_w9_keeps_the_fill_readme holds r2's README byte-equal
  through the whole --apply window and the pinned rollbacks. M7 and M8
  are caught.
- Section 1: met. NFS7-window-plan.md:41 says "running
  `5.14.0-741.35.1.el9_9` (W0 r1, r2; 741.33.1 was zq3-r31's pin)".

BLOCKING:
- none

NON-BLOCKING:
- M5 survives: no test runs lan-check with something listening on port
  111. lan-check is W1b's post-reboot proof of R1's end state (and W5b's).
  The line is correct by reading, but nothing holds it. Suggested test:
  give the LanPin/lan-check fake fx.NOT_RECORDED['ss port 111
  (listening)'] and assert a failure that names port 111. This changes no
  tool, so it does not affect the r3 fill's hashes.
- The R1 rationale in NFS7-r2-fixes.md rests on mount.nfs behaviour. It
  could cite the nfs-utils source points above (network.c
  nfs_probe_nfsport/nfs_probe_mntport early return, stropts.c
  nfs_verify_lock_option), because nfs(5) states the nonzero-port case
  only by implication.
- As the commit says, `ss` on Rocky is assumed. r2 did not record it.
  The W1 apply fails closed if it is missing (no_portmapper returns 1).

Verdict: PASS
```

## Review round 6

```
Review round 6 for task a55b (NFS7 window tools)
Branch: claude/worker-card-task-vyp1va at 29b6898f, after window r3 (STOP
at W4's dry run; evidence origin/a55-w0-fill-r3 db9f8fa6,
docs/lab/results/20261218-nfs7-r3/). Host: vm (cloud container). No `ask`
CLI and no crap-check script here; neither is a blocker. The container
restarted mid-round; the suite had finished before it. Plants ran in
throwaway `git worktree`s inside the repo, never committed.

Checks run:
- Full tools/lab suite on 29b6898 (git worktree): 973 tests, FAILED
  (failures=2, skipped=26). Only the known two: test_nfs_scripts
  HungServer nfs-cost, "ss missing" (no `ss` in this container). No
  shellcheck failures with 0.12.0.
- shellcheck 0.12.0 -x on tools/lab/nfs7-*.sh: rc 0, no findings at
  task-r5 or at 29b6898.
- Doc checks at 29b6898, all OK:
  - check_doc_size: 173 live docs;
  - check_readme_size: 107 lines;
  - doc_index check: NFS7-r3-fixes.md is listed;
  - check_links --live;
  - tools/docs unittests.
- Plants and mutants in a copy:
  - Modules for P1-P4: test_nfs7_stepdry, test_nfs7_window,
    test_nfs7_tools.
  - Modules for M1-M4: test_nfs7_window, test_nfs7_blockers,
    test_nfs7_stepdry.

    CAUGHT P1 dry run skips an existing-state check: start() skips the
              config and bin_ok in every dry run (CONFIG exists from W4 for
              W6/W7). FAILED: test_restart_falls_back_to_refuse_all.
    CAUGHT P2 a dry run that writes (serve): volume-init's `cmd mkdir` ->
              `mkdir`. FAILED: StepDryRuns W4 and W8, test_volume_init,
              test_serve.
    CAUGHT P3 a dry run that writes (driver): stage_rocky writes in a
              dry run. FAILED: StepDryRuns W6, W7, W8 and
              DryRun.test_every_action_on_every_journal_state.
    CAUGHT P4 --g8 without the dead-man passes with --apply.
              FAILED: test_g8_needs_the_dead_man.
    CAUGHT M1 W3 overwrites an existing copy.
              FAILED: W3Copy.test_an_earlier_copy_that_differs_is_kept.
    CAUGHT M2 W3 skips the SHA comparison with W0.
              FAILED: W3Copy.test_a_byte_copy_other_than_w0s_stops_w3.
    CAUGHT M3 W5b's new check (one interface, not the LAN one) removed.
              FAILED: test_w5b_network1_mac_on_more_than_one_interface_fails_closed.
    CAUGHT M4 lan-check's 10-hfs-lan.link check removed.
              FAILED: test_w5b_f0_renamed_by_another_link_file_fails_closed,
              test_lan_check_fails_when_the_name_moved.
- Probe for the rule (reviewer-only test, not committed;
  test_r6gap.py, which subclasses test_nfs7_stepdry.StepDryRuns):
  - Setup: append one line to the staged f3 bin/homelabfs, which W4's
    apply staged, for W8's dry run only.
  - Result: W8's dry run gives rc 0 and RESULT PASS W8.
  - It prints, for all 18 W8 volumes: "+ check: .../bin/homelabfs is
    executable with SHA-256 ... (made with --apply; checked then)".

Findings per item:
- The rule: NOT met for one check (BLOCKING below). The other skips are
  correct.
  - Correct: start() skips only when config.json is missing. In W6 and
    W7 the config exists and bin_ok runs; P1 shows that is held.
  - Correct: stop --g8 skips only when the dead-man is not running, and
    W6.5's dead-man is started in the same step by `life w6`. With
    --apply it refuses; P4 shows that is held.
  - Correct: need_holder skips only when no holder runs. Each step ends
    with ns-down, so the holder is never earlier-step state. With --apply
    it fails.
  - Correct: ns-up's run_base_ok and nfs7-client.py SHA are skipped in
    every dry run, but stage_rocky's apply re-makes the directory
    (`mkdir -p`, `chmod 0700`) and the script in the same step, right
    before ns-up. Acceptable; see NON-BLOCKING.
  - Not correct: volume-init (nfs7-serve.sh:381-386) skips the staged
    binary's existence and SHA in EVERY dry run. W8 does not re-stage, so
    in W8 the binary is earlier-step state (W4). start() for a W8 volume
    skips bin_ok as well, because the config is missing. The probe shows
    the result: a W8 dry run passes over a wrong binary. Before 29b6898,
    W8's dry run checked it.
- Real mode and test_nfs7_stepdry: met.
  - The serve and client tools run for real in fake f3 and Rocky roots
    that keep state. W0-W5c are applied through the real driver. The
    roots before W4 hold no run directory, as r3's W3/state.txt records,
    and the test asserts that.
  - What the roots do not model (switch, NIC, Rocky LAN) is the usual
    fake host, built from fixtures.
  - The run name inside the roots is r1's (W.RUN). That is cosmetic.
  - Every dry run from W4 to W9 and the rollbacks after W4, W5c and W8
    assert two things: only read-only commands (W.read_only on the call
    log) and both roots unchanged (tree compare). P2 and P3 fail as
    required.
- Audit (W5, W5c, W9, rollback have no such dependency): confirmed.
  - W5 only runs `vms.sh --dry-run`.
  - W5c prep-net checks existing state in its dry run: new_if, an
    existing connection or table must be journaled by this run, and low
    chains. prep_net_verify (what its own apply makes) runs only with
    --apply.
  - W9's serve cleanup checks the pin, PASSED/FAILED and the lifetime on
    existing state.
  - The rollback calls (nfs7-rocky.sh rollback, nfs7-net.sh rollback)
    are unchanged and covered by DryRun on every journal prefix.
- W3 second copy: met. w3_copy (nfs7-window.sh:768-787):
  - The copy is a read-only `doas -n cat` into a mktemp file.
  - Its SHA-256 must equal W0's conf_sha. If not, W3 stops and the temp
    copy is kept.
  - An existing rocky.conf.before must be byte-equal (cmp), or W3 stops
    and the old file is kept. It is never overwritten.
  - The dry run only prints. r3's recorded copy (W3/state.txt) has the
    recorded SHA c101adf1... M1 and M2 are caught.
- W5b lan-check: met.
  - The rename from the initramfs name enp0s5f0 to enp0s5 by
    10-hfs-lan.link passes (test_w5b_rename_from_f0_by_the_link_file_passes).
  - Each of these fails closed:
    - the name left at f0 (lan_facts: "is on 'enp0s5f0'");
    - renamed by another .link file;
    - network1's MAC on more than one interface, or on enp0s5.
  - M3 and M4 are caught.

BLOCKING:
- tools/lab/nfs7-serve.sh:381-386 (volume_init) skips a check on EXISTING
  state in a dry run: the staged bin/homelabfs and its SHA-256. In W8 that
  binary comes from W4 and is not re-staged. start() (nfs7-serve.sh:221)
  also skips bin_ok for a W8 volume. W8's dry run therefore passes over a
  wrong or tampered binary (probe above). --apply still fails closed, but
  the rule says only checks on what --apply makes may be skipped.
  Fix, tried here:
    volume_init: `if [ "$APPLY" = 1 ] || [ -e "$BIN" ]; then <the two
      checks>; else dry_check ...; fi`
    start:       in the dry branch, keep the config dry_check and add
      `[ ! -e "$BIN" ] || bin_ok`
  With this fix, the probe's W8 dry run fails with "bin/homelabfs does not
  match --bin-sha", and test_nfs7_stepdry still passes (OK). Make the
  probe a test in test_nfs7_stepdry (red first).

NON-BLOCKING:
- ns-up skips run_base_ok in every dry run. When the run directory
  already exists (the W7 and W8 dry runs), check where it resolves
  (`realpath` under /var/tmp or /run). That is existing state, and today
  only ns-up --apply checks it, after stage_rocky has already written
  through the path.
- P1 is caught only by test_nfs7_tools (a unit test of start). No step
  test of test_nfs7_stepdry fails on it. The W6 and W7 step tests could
  assert that the dry run ran bin_ok ("+ check" absent for an existing
  config).

Verdict: BLOCKED (one existing-state check skipped in W8's dry run; a
small fix, shown above, closes it)
```
