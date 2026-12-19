# Review round 1 for task a55 (B6)

Reviewed: branch `claude/worker-card-task-vyp1va` at `f86b97f` against
`origin/main` (`1c1c1d6`). Reviewer host (`uname -n`): `vm`.

The branch name in the review order was garbled (a scratchpad path,
`.../extra-a55b6.md`). The header names `claude/worker-card-task-vyp1va`, so
that branch was reviewed. Its content is not the phase 1 paper plan quoted in
the order: it is the B6 round after window r5. The diff holds:

- `a6d87ec`, `80de9df` (merged by `fbdebe0`): the evidence of fill and
  window r5, recorded on the lab. Read as evidence, not reviewed as code.
- `f86b97f`: B6 (`nm-private`, `boot-check`, `undo-w3`, W0's assumption
  checks, the run directory rule, docs, tests). This is the reviewed change.

```text
Review round 1 for task a55
Checks run:
- ask info, crap-check.sh: not available in the cloud (not run; no Go changed).
- git diff origin/main...HEAD: 63 files; no .go, go.mod, golden or testdata
  file changed, so go build/test/-race and the frozen 9p packages do not apply.
- bash -n nfs7-rocky.sh nfs7-window.sh: OK. shellcheck: not installed here
  (the suite's shellcheck tests skip; the base-count claim is not verified).
- python3 -m unittest test_nfs7_r5: 36 tests OK.
- Full tools/lab suite at HEAD: 1028 tests, 2 failures, 29 skipped.
  Base fbdebe0: 992 tests, the same 2 failures, 29 skipped.
  Both failures are test_nfs_scripts.HungServer ("FAIL ss missing": no ss in
  this container). 1028 = 992 + 36. No new failure.
- Red first: test_nfs7_r5 against the base nfs7-rocky.sh and nfs7-window.sh:
  42 failures and 1 error, as the commit message says.
- Lost tests: every test and class name of origin/main under tools/lab and
  tools/docs still exists (2133 -> 2164 names); no file deleted.
- Mutants (15): 12 killed, 3 survived.
  Killed: drop-in with no-auto-default=*; wg0 45 s limit; wait-online 30 s
  limit; nm-private deletes any profile; Rocky run directory accepted; the
  no-auto-default=* check; undo-w3 STOP runs the rollback chain; no Rocky
  restart after a failed rollback; W0 skips the assumptions; undo-w3 uses
  r6's run name; stray run directory entries accepted; boot-check ignores
  the NM connection on the card.
  Survived: M10 (W5b apply does not call boot-check), M11 (W1 does not call
  nm-private), M15 (boot-check's card MTU fault does not fail it).
- Docs: check_readme_size OK; check_doc_size --base origin/main OK;
  doc_index check OK (183 lines, 18838 bytes); check_links --live OK;
  tools/docs unittest 62 OK. NFS7-window-plan.md is at 600 lines, 39919
  bytes (main: 600, 39567).
- Scope: lab tools, their tests, docs and r5's evidence only. No daemon
  wiring, no Takeover text or code, no v1/E2 golden or format.

BLOCKING:
1. tools/lab/nfs7-window.sh:1023 (w1) and :1194 (w5b): the wiring of the fix
   into the window is not tested. With the nm-private call removed from w1,
   or the boot-check call removed from w5b's apply, test_nfs7_r5,
   test_nfs7_window and test_nfs7_stepdry all pass (mutants M11, M10). The
   only W5b assertion (test_nfs7_r5.py:446) reads the dry run's printed
   string at nfs7-window.sh:1184, which is separate from the real call. So
   "nm-private runs in W1 after lan-pin" and "W5b stops on a failed
   boot-check" would pass if the driver did nothing. To see it: replace
   either call with `:` and run those three modules. Wanted: one test that
   W1's dry run and apply call `nfs7-rocky.sh nm-private --run RUN`, and one
   that W5b's apply calls boot-check and stops when it fails.
2. docs/lab/NFS7-window-plan.md:394-396 (W5b "Expected"): it still says the
   new interface is "down". Window r5 stopped on exactly this line
   ("DIFFERENCE 1: §6 expects ... down. Observed UP", W5b.log). B6 removes
   the default profile, but not the UP state: r5's own journal
   (W5b-rocky-after.txt) shows NetworkManager taking the card to
   `unavailable`, then "carrier: link connected" and `disconnected`, before
   it starts any profile. The card is not set unmanaged (D1), so NM raises
   the link with no profile too. `ip -br link` in r6's W5b will then most
   likely show `enp0s5f1 UP` again, and the operator rule (any difference
   from §6 ends the window) stops r6 at the same place, with W3 applied and
   Rocky running. This cannot be proven here (no lab), but the recorded
   journal supports it. Wanted: §6 W5b and NFS7-r5-fixes say what is
   expected after B6 (no NM connection and no IPv4 address on the card; the
   link may be UP), in line-neutral form.

NON-BLOCKING:
- boot-check's MTU fault is not isolated (M15): 
  test_boot_check_slow_wait_online_and_card_mtu already fails on the slow
  wait-online, so dropping `bad=1` for the MTU passes. A case with only the
  MTU wrong would pin it.
- nfs7-rocky.sh boot_check waits only while wait-online is `activating`.
  If it reads the units between wait-online's exit and wg-quick@wg0 becoming
  active (wg0 `activating`), it fails W5b although the boot is fine. The
  window is short and it fails closed, but a false STOP at W5b leaves W3
  applied. Untested. Waiting on wg0 `activating` too would close it.
- nm_on_card lists only connections that have the card as DEVICE at that
  moment. A default profile between two DHCP attempts has no device. In
  boot-check the wait-online limit still catches that boot; in nm-private
  (card present) such a profile would be missed. Not r6's path (the card is
  absent at W1).
- Plan §6 W1 does not name nm-private, and W5b's STOP list does not name
  boot-check. The plan is at its line limit and D1/D3 in NFS7-r5-fixes say
  it. The operator will see `+ install ... 90-hfs-nfs7-private.conf` in
  W1's dry run with no §6 line to match; a few words in the existing W1
  "Then (B1)" bullet would avoid a doubt at the window.
- D4 says undo-w3 runs "under r6's reviewed fill before r6's W0". W0 cannot
  pass before undo-w3 has run, so what is reviewed before `undo-w3 --apply`
  can only be plan.json and undo-w3's dry run. Say so in D4 or in the r6
  fill order, so the "run only reviewed fills" rule has a clear object.
- undo-w3 on a failed rollback starts Rocky but does not wait for SSH or
  run lan-check. Fine as a STOP; the report should tell the operator to
  check it.
- lan-unpin removes the drop-in only under the run whose journal has
  nm-conf (r6). A later run finds it "already in place" and cannot remove
  it. This matches the `.link` rule; the end-of-project reminder should
  name the run to use.
- ASSUME_PY and KEEP_PY are long inline Python blocks (about 80 and 150
  lines of top-level script) in nfs7-window.sh. The shell functions
  themselves are under 50 lines.
- Proven only on fakes, as the commit and NFS7-r5-fixes say: undo-w3, NM's
  behaviour with `no-auto-default+=mac:` and after the delete, the 30 s and
  45 s limits, and r5's net.journal and rocky.journal contents
  (fx.NOT_RECORDED). The fixture lines match the tools' journal forms
  (nfs7-net.sh:176-278, prep_packages "installed-before") and r3's real
  journal in r5's W0 read.
- Doc sizes: all checks pass. NFS7-window-plan.md has no line left (600).
- REVIEW-a55.md sits at the repository root on branch a55-review-1 only; it
  has no docs/Index.md line and must not be merged.

Verdict: BLOCKED
```

Claims checked and found true: the drop-in names only MAC
`58:9c:fc:0a:55:02` and never `*`; the LAN profile is not touched; `rollback`
keeps the drop-in; `lan-unpin` is refused while the card is present; a STOP of
`undo-w3` does not run the rollback chain; a failed rollback starts Rocky
again; every `undo-w3` tool call names r5; W0 stops on r5's end state with
each listed reason and passes on r6's start; a Rocky run directory, a stray
entry, an unnamed volume, a symlink and an unknown run each stop W0. Hard
rules: Rocky is stopped only through `vms.sh stop-rocky`, no guest runs with
Rocky, nothing touches iormesh, the sink, production NFS or key material, and
r5's run directory and volume `w6` are kept.

Note: branch `a55-review-1` already existed on the remote with the phase 1
plan review of `claude/worker-card-task-c7hjyu` (round 1 BLOCKED, round 2
PASS). It was merged here, not overwritten; that review's text is this file at
commit `3766d72`.

# Review round 2 for task a55 (B6)

Reviewed: `claude/worker-card-task-vyp1va` at `05c7811` (one commit on top
of `f86b97f`). Reviewer host (`uname -n`): `vm`. The orchestrator's
conditions (a) to (g) were not in the round 1 order, so they are checked
here for the first time.

```text
Review round 2 for task a55
Checks run:
- ask info, crap-check.sh: not available in the cloud (not run; no Go changed).
- shellcheck: not installed here; the orchestrator runs it locally. bash -n
  nfs7-rocky.sh nfs7-serve.sh nfs7-window.sh: OK.
- Full tools/lab suite at 05c7811 (clean worktree): 1038 tests, 2 failures,
  29 skipped. The 2 failures are the same test_nfs_scripts.HungServer cases
  as on the base ("FAIL ss missing"). 1038 = 1028 + 10 new. No new failure.
- Mutants (9 applied, all killed):
  M11 (W1 without nm-private): 3 Wiring failures.
  M10 (W5b apply without boot-check): 2 Wiring failures.
  M15 (MTU fault not fatal): 1 failure.
  IPv4 on the card not fatal: killed. No wait while wg0 activates: killed.
  volume-init skips an existing staged binary: 2 failures (test_nfs7_tools
  and the W8 dry run in test_nfs7_stepdry). start skips it: killed.
  nm-private before lan-pin: killed. W5b ignores a failed boot-check: killed.
- Docs at 05c7811: check_readme_size OK; check_doc_size --base origin/main
  OK; doc_index check OK; check_links --live OK; tools/docs unittest 62 OK.
  NFS7-window-plan.md 600 lines, 40164 bytes; NFS7-r5-fixes.md 147 lines.

Round 1 items:
1. Wiring tests: FIXED. M10 and M11 fail now.
2. W5b expectation: FIXED. Plan §6 W5b (line 396) and boot-check both say no
   NM connection and no IPv4 on the private card, link may be up; the STOP
   list names boot-check and W1 names nm-private.
3. Staged binary (a55b round 6): FIXED. A line appended to the staged
   bin/homelabfs fails W8's dry run with "does not match --bin-sha",
   read-only; volume-init and start skip the check only while the binary
   is not staged.

Observer conditions:
(a) MET. The drop-in holds only `no-auto-default+=mac:58:9c:fc:0a:55:02`;
    a test rejects any `*` and proves the LAN profile row unchanged and no
    nmcli call naming its UUID or `modify`. W0 stops on a global `*`.
(b) MET. nm-conf and nm-auto-del are journaled, with a dry run that changes
    nothing; a profile not under /run/NetworkManager/system-connections/ is
    refused with no delete. Plan §9 names the drop-in and the profile that
    is not restored; the reminder names lan-unpin and its run; rollback
    prints both lines.
(c) MET. boot-check is read-only (no changing call in its tests): no
    connection, no IPv4, wait-online success in under 30 s, wg0 active
    under 45 s. Lost SSH: stop_window's rocky_lost reports
    ROCKY-UNREACHABLE and rolls nothing back (test_nfs7_blockers.py:491);
    Rocky stops only through vms.sh stop-rocky (`vm stop`).
(d) MET, with the stated gaps. Compared f3_r5_end and rocky_r5_end with
    final/f3.txt, final/rocky.txt, W3/state.txt and W5b-rocky-*.txt: vm
    list, vmm, swap, switch list, the network1 keys, rocky.conf SHA-256
    b0ed1e08..., the last bhyve line, the run directory entries, both keep
    listings, addr, route, nmcli and nft tables are the recorded text.
    Built, not recorded (all in fx.NOT_RECORDED): r5's net.journal and
    rocky.journal (forms match nfs7-net.sh, prep_packages and r3's real
    journal), boot timings, `ip -o link`, units, NM config, zone, mount
    helper. Small differences that no check reads: the vm-hfsnfs block has
    no member line although Rocky runs with tap1; wg0 shows `state UP`
    (real: UNKNOWN); the nmcli section has no wg0 row.
(e) NOT MET. See BLOCKING 1.
(f) MET. Accepted: r5's keep entries (journal finished), and on f3 only a
    plain run directory of a committed earlier run holding bin/, bin.sha256,
    serve.journal and the volumes its journal names. Each of these stops
    W0, by test and mutant: a Rocky run directory, a stray file, an unnamed
    volume, a symlink, an unknown run, the current run's directory, a
    missing section.
(g) MET. Order: evidence and facts of r5, pin check, nfs7-net.sh status,
    snapshot, W2's checks and clean stop, r5's rollback, admission and
    start, SSH, kernel, lan-check, boot-check. What a failure leaves:
    - before the stop (evidence, pin, status, replication busy, someone
      logged in, iormesh not clean): nothing changed;
    - the stop does not finish in the bounded wait: Rocky as it is, never
      forced;
    - the rollback fails: Rocky is started again. nfs7-net.sh restores
      rocky.conf before it destroys the switch, so Rocky never starts with
      network1 and no switch;
    - admission or replication refuses the start after a good rollback:
      Rocky stays stopped, STOP reported;
    - no SSH, another kernel, lan-check or boot-check fails: STOP, no
      rollback chain.
    Journal: intent undo-w3, rocky-stopped, rocky-started, result undo-w3,
    in r6's evidence; r5's net.journal gets rollback-conf and
    rollback-switch. The apply test pins the changing calls to exactly
    four: pin-check --run r5, stop-rocky, r5's net rollback, start-rocky.
    No call names lan-pin or lan-unpin, iom1-3, another VM, f0, f1 or f2;
    vms.sh start-rocky refuses unless hfs-test0-2 are stopped.

BLOCKING:
1. Condition (e), tools/lab/nfs7-window.sh:602-626 (rocky_preflight) and
   ASSUME_PY: W0 does not read these things the later steps need on Rocky.
   - `nc` (nfs7-rocky.sh:351, W5c's prep_net_verify). If nc is not
     installed, `timeout 10 nc` exits 127, the tool takes that as "did not
     reach f3", the drop counter does not rise, and W5c fails with "the
     out drop counter did not rise". That is a STOP after W3 and W5b, with
     the card in Rocky again. No recorded read shows nc on Rocky.
   - `python3` with the sqlite3, mmap and fcntl modules (nfs7-client.sh:233,
     nfs7-client.py:282): every W6-W8 workload.
   - `unshare`, `nsenter`, `setsid`, `systemd-inhibit`, `timeout`
     (nfs7-client.sh:131, 159, 185) and `ping` (nfs7-rocky.sh:347).
   - /var/tmp on Rocky resolving under /var/tmp (nfs7-client.sh:104) and
     having free space.
   On f3 the serve tool's commands (daemon, uuidgen, sha256, sockstat) are
   FreeBSD base; free space in /var/tmp for the volumes is not read.
   To see it: no `== ` section in rocky_preflight names any of them, and
   B6_FAULTS has no such fault. Wanted: one read-only W0 section (for
   example `command -v` for each and `python3 -c 'import sqlite3, mmap,
   fcntl'`), a fail-closed check in ASSUME_PY, a row in the assumption
   table, and a fault test for each.

NON-BLOCKING:
- docs/lab/NFS7-r3-fixes.md:31-36: the new paragraph sits inside the
  table, so the `| W5b | ...` row after it is no longer part of the table.
  Move the paragraph below that row.
- undo-w3's message "Rocky is started again as it was" is not exact when
  rollback-conf passed and the switch destroy failed: Rocky then starts
  without network1. That is safe; the message could say so.
- After a good rollback, a refused start (replication busy for the whole
  wait, or admission) leaves Rocky stopped. It is reported; the operator
  note for undo-w3 should name it.
- Still proven only on fakes, as stated: undo-w3, NM's handling of
  `no-auto-default+=mac:` and of the deleted profile, the 30 s and 45 s
  limits, and that the card link is up without a profile in r6
  (boot-check accepts either).
- Doc sizes pass; NFS7-window-plan.md stays at 600 lines.

Verdict: BLOCKED
```

# Review round 3 for task a55 (B6), condition (e) only

Reviewed: `claude/worker-card-task-vyp1va` at `dfb7c0d` (one commit on top
of `05c7811`). Reviewer host (`uname -n`): `vm`.

```text
Review round 3 for task a55
Checks run:
- ask info, crap-check.sh, shellcheck: not available here (no Go changed;
  the orchestrator runs shellcheck). bash -n nfs7-window.sh: OK.
- Full tools/lab suite at dfb7c0d (clean worktree): 1043 tests, 2 failures,
  29 skipped. The 2 failures are the same test_nfs_scripts.HungServer cases
  ("FAIL ss missing"). 1043 = 1038 + 5 new. No new failure.
- Mutants (7): 6 killed, 1 survived.
  Killed: no Rocky tools check (52 failures); no f3 tools check (34); free
  space not compared (2); Python import ignored (1); realpath ignored (2);
  `nc` dropped from ROCKY_TOOLS (1).
  Survived: R4, a tool with no line at all in the read is accepted
  (`!= "ok"` changed to `== "MISSING"`).
- Docs at dfb7c0d: check_readme_size, check_doc_size --base origin/main,
  doc_index check, check_links --live and the tools/docs unittest: all OK.
  NFS7-r5-fixes.md 167 lines with a summary block; plan 600 lines. The
  NFS7-r3-fixes table is whole again (round 2 note).

The four points:
1. MET. Every round 2 item is read in W0 and checked fail closed: nc,
   python3, unshare, nsenter, setsid, systemd-inhibit, timeout, ping
   (`== tools`, command -v); sqlite3, mmap, fcntl and the other imports of
   nfs7-client.py (`== python modules`); /var/tmp's real path and free
   space on Rocky and on f3 (`== var tmp`). Each tool on each host has its
   own fault case, and a missing section stops W0. Removing a check fails
   the tests (mutants above).
2. MET. F3_MIN_FREE is 2 GiB: 19 volumes (w6 and W8's 18, 3 profiles x 6)
   x 64 MiB (nfs7-serve.sh LOGICAL=67108864) = 1216 MiB, plus binary and
   logs, rounded up. I checked both numbers against the tools. Rocky's
   256 MiB holds no volume data (script, journals, mount points); it is a
   chosen margin, stated as such.
3. MET. The new lines are `command -v` (a shell builtin), one
   `python3 -c 'import ...'`, `realpath /var/tmp` and `df` on that one
   path. None writes to the hosts and none touches the network or another
   mount. No timeout wraps them; like W0's other reads they rely on ssh's
   ConnectTimeout. A stall would need /var/tmp's own filesystem to hang.
4. MET, with two base commands left out (see NON-BLOCKING). My own sweep of
   nfs7-rocky.sh, nfs7-client.sh, nfs7-client.py, nfs7-serve.sh,
   nfs7-net.sh and the driver's remote calls found no other command or
   module outside ROCKY_TOOLS, F3_TOOLS and PY_MODULES. nfs7-client.py
   starts no subprocess, and a test compares its imports with PY_MODULES.

BLOCKING: none

NON-BLOCKING:
- F3_TOOLS lacks `cp` (nfs7-net.sh:229, 261: W3's byte copy and its
  rollback) and `date` (nfs7-net.sh:64, nfs7-serve.sh:89-90). Both are
  FreeBSD base, and r5's W3 ran both on f3 (W3.log, the journal's time
  stamps), so no real-host risk; add the two words at merge for a complete
  list.
- R4: no test for a tool that the read does not list at all. The code
  fails closed ("was not read"); one case would pin it.
- The free-space minimums are constants with the sum in a comment. No test
  ties them to LOGICAL or to the volume count, so a later change of either
  would not move them.
- `python3 -c` without `-B` could write a .pyc if a standard module had
  none. The rpm ships them, so nothing is written in practice; `-B` would
  make the read strictly read-only.
- If W0 finds `nc` missing on Rocky, the plan has no step that installs it
  (W1 installs nfs-utils only). The fill would stop at W0, before any
  change; the operator then needs a decision.
- Unchanged from round 2: undo-w3, NetworkManager's handling of the
  drop-in, and the boot limits are proven only on fakes.

Verdict: PASS
```

# Review of B7 for task a55 (one round)

Reviewed: `claude/worker-card-task-vyp1va`, commits `3256510` and `992677f`
on top of the undo evidence `9e60e98`. Only the B7 diff was reviewed
(tools/lab and docs/lab; the branch also carries merges of main).
Reviewer host (`uname -n`): `vm`.

```text
Review round 1 for task a55 (B7)
Checks run:
- ask info, crap-check.sh, shellcheck: not available here (B7 changed no
  Go; the orchestrator runs shellcheck). bash -n nfs7-net.sh
  nfs7-window.sh: OK.
- Full tools/lab suite at 992677f (clean worktree): 1061 tests, 2 failures,
  29 skipped. The 2 failures are the known test_nfs_scripts.HungServer
  cases ("FAIL ss missing"). The chain test is green.
- Red first: test_nfs7_r6undo against the old nfs7-net.sh and
  nfs7-window.sh (9e60e98): 30 failures, with the real host's lines "FAIL
  slot check: want exactly one virtio-net (network0), found: 0:5:0 0:5:1"
  and "RESULT STOP undo-w3 (dry run: nothing to roll back)".
- Mutants on the tools (15, all killed). The worker's six: no undo-check
  call (6 failures); M0_LIVE off (3); network1 slot equality off (3); ssh
  check off (1); rocky.conf delta check off (3); G1 copy check off (1).
  Mine: two-NIC count off; a begun rollback accepted; copy SHA not compared
  with --conf-sha; absent switch accepted; undo_free off; window steps
  allowed before undo-w3; two folders for one run accepted; G1's --conf-sha
  comparison off; undo-check accepting --apply.
- Mutants on the list (2, both caught): an entry removed fails
  test_every_command_is_recorded_or_listed; an entry added that the chain
  does not send fails test_no_listed_command_has_a_recording.
- Probe: `cleanup` and `rollback` in a folder whose journal has
  `intent undo-w3`: both run, rc 0, not refused (see BLOCKING 1).
- Docs at 992677f: check_readme_size, check_doc_size --base origin/main,
  doc_index check, check_links --live and the tools/docs unittest: all OK.
  NFS7-r5-fixes.md 222 lines, 14283 bytes, with a summary block.

The six points:
1. MET. `status` prints the state and the slot list and judges nothing.
   `undo-check` refuses --apply and passes only on: two virtio-net at
   0:5:0 and the plan's 5:1 with no slot twice; rocky.conf = byte copy
   plus W3's three keys; the copy's recorded and real SHA-256 = --conf-sha;
   switch and bridge present; journal with switch-apply and nic-apply
   rc=0 and no rollback begun. Each other state has a named failure and a
   fault case. undo-w3 runs in D4's order: r5's evidence, snapshot, ssh,
   pin, undo-check, W2's checks and stop, rollback, admission and start,
   checks.
2. MET. rollback_conf compares the copy with its record and with
   --conf-sha before the "already equal" return, before the refusal while
   Rocky runs and before `cp`; the dry run prints the PASS line. Only the
   pin gate runs earlier.
3. MET. The dry run calls rocky_start, which prints the projection:
   available = M0 read now with Rocky running + 12 GiB, and stops if it is
   not admitted.
4. NOT MET in one part. Met: preflight and `run --step` are refused in an
   undo folder; undo-w3 is refused in a folder with window steps;
   from_evidence and W0's keep lookup refuse a run named by two committed
   folders; no committed pair of folders shares a run name today. Not met:
   see BLOCKING 1.
5. MET. test_nfs7_chain walks undo-w3 (r6), W0-W9 and the rollback (r7)
   from r5's recorded end, each dry run then apply. nfs7_recorded.py
   takes answers only from the committed r6-undo files and matches on host,
   state, command line and stdin SHA-256 (command only when there is no
   stdin). The list is committed with a kind column, must equal what the
   walk finds, and may not grow against the base revision. Fake answers
   are reported as ASSUMED per step; the dry run of undo-w3 shows 5
   RECORDED and 5 ASSUMED.
6. The worker's strict reading is right as the default. Using an earlier
   window's read for a state after undo-w3 would assert that undo-w3
   restores that state, which nothing has proven on the lab. Of the 41 I
   checked 11 against r5's files:
   - guest `uname -a` at W5 (W5/uname.txt): raw output, and the guest does
     not depend on Rocky's or f3's leftovers. Could be used safely.
   - f3 snapshot heredoc at W1b, W2 and W5b (W1b-admission.txt,
     W2-after.txt, W5b-admission.txt): the heredoc reads vm list, vmm,
     swap, memory, daemons and port 32049 only, none of which the
     leftovers touch. Usable with low risk, but only if "same step of an
     earlier window" is accepted as the same state.
   - Rocky `uname -r` after a reboot: depends on the kernel only; r5 holds
     it raw in W5b-rocky-after.txt. Low risk under the same condition.
   - iormesh check (W2-iormesh.txt): holds a time stamp, PIDs and counts,
     so it is exact for one boot only. Not usable.
   - the devices line at W5b: W5b-slots.txt is the driver's parsed list,
     not the grep's raw output, and the log will have more starts. Not
     usable.
   - `ip -br link` at W5b (W5b-links.txt): read with NetworkManager's
     profile active; the card's state without it is B6's open point. Not
     usable.
   - zrepl dump: changes with time, not with the step. Not usable.
   - `who`, `true`, `test -e ...PINNED`: no raw output was recorded.
   So at most five entries could be taken, none of them a check that
   decides a step. Leaving them listed loses nothing.

BLOCKING:
1. tools/lab/nfs7-window.sh:1758 (`cleanup`) and :1752 (`rollback`): these
   two window actions are not guarded by undo_free. With a journal holding
   `intent undo-w3`, `cleanup` runs W9 and `rollback` runs the rollback
   chain under the undo run's name. docs/lab/NFS7-r5-fixes.md D4 says "The
   driver refuses W0-W9 in a folder whose journal has undo-w3", which is
   false for W9. With --apply, W9 calls `nfs7-rocky.sh pin-check` and
   `rollback --run <undo run> --apply`, which make a keep directory for the
   undo run on Rocky, against "RUN gets no keep or run directory"; the next
   W0 then stops on it. To see it: test_nfs7_r6undo.OneRunOneFolder with
   the journal of test_window_steps_refused_in_undo_w3s_folder, then
   `main cleanup` and `main rollback`: rc 0, no refusal. The test covers
   preflight and W1 only. Wanted: undo_free in both actions and the two
   cases in that test, or D4's sentence narrowed to what the driver does.

NON-BLOCKING:
- Both folder guards read the journal, which only an apply writes. After
  an undo-w3 dry run alone a window step is still accepted in that folder,
  and after a W0 alone (never journaled) undo-w3 is accepted. Mixing is
  caught at the first apply of the other kind, so it fails closed. The
  test for the reverse case uses a journal with `intent W0`, a line the
  real W0 never writes; `intent W1` would be the real case.
- test_the_list_only_shrinks compares the number of entries, not the set.
  Every tool edit changes the SHA in the keys, so a set comparison is not
  possible as designed; the other two tests keep the list equal to what
  the walk finds.
- KEEP_PY's evidence lookup now loads every docs/lab/results/*/plan.json.
  One unreadable or non-object plan.json in any results folder would stop
  every W0 keep check. Fail closed; all are readable today.
- undo-check prints the bridge members but does not require tap1 while
  Rocky runs; the rollback's own member check covers the destroy.
- Still not proven on the lab: undo-w3's apply, and every state after it
  (14 states, 506 of the 511 list entries are applies or reads after one).

Verdict: BLOCKED
```

# Re-check of the B7 blocking item (273bc74)

```text
Review round B7 re-check for task a55
Checks run (clean worktree of 273bc74, host vm):
  - red first: test_nfs7_r6undo.OneRunOneFolder with the 992677f driver ->
    1 failure, "0 != 2 : (('rollback',), '')"; with the 273bc74 driver -> OK.
  - mutant: undo_free removed from rollback) -> OneRunOneFolder FAILED (killed).
  - mutant: undo_free removed from cleanup)  -> OneRunOneFolder FAILED (killed).
  - python3 -m unittest test_nfs7_r6undo test_nfs7_chain test_nfs7_window
    -> Ran 62 tests, OK.
  - bash -n tools/lab/nfs7-window.sh -> ok.
  - check_doc_size.py --base origin/main, doc_index.py check,
    check_links.py docs/lab/NFS7-r5-fixes.md -> all OK.
  - sweep of main(): plan (no guard, local, stated in D4), preflight, run,
    rollback, cleanup all call plan_ok then undo_free; undo-w3 has the
    opposite guard (refuses a journal with ' intent W[0-9]'). No other
    action exists; anything else goes to usage.
  - not run here: shellcheck (not in this VM; the orchestrator runs it),
    the full tools/lab suite (the order asked for three modules).
BLOCKING: none
NON-BLOCKING:
  - The test asserts on rollback before cleanup in one loop, so on the old
    driver only rollback is reported; the cleanup guard is proven by the
    mutant above, not by the red run. A subTest per action would show both.
  - The undo-w3 folder test's W1 journal line (my earlier note) is now in.
Verdict: PASS
```

# Re-check of B7's merge with main (baca09c, merge 63a260e)

```text
Review round B7-on-main re-check for task a55
Checks run (clean worktrees of baca09c and origin/main 538406c, host vm):
  - test_nfs7_fixtures.NoHandWrittenHosts at baca09c -> 3 tests OK. The probe
    diff only adds lines (SCAN_PLANTS 26 -> 33); the scan reports exactly the
    33 plant lines, so every old plant is still reported.
  - my own probes (scratchpad attack.py, attack2.py), each one probe file
    given to fakescan.scan(), with a control (same code, file outside
    harness/) run on baca09c and on origin/main:
      reported, as asked: an answer written to harness/<other name> (Python
      test and shell); a shell fake that cats, cps, mvs, lns, dds, heads,
      seds, greps a harness file; `s=$(cat ..); echo "$s"`; a Python fake
      that prints open(harness).read() or a name bound to it, or writes it
      into an answer file, or passes the path to shutil/subprocess.
      NOT reported (see BLOCKING): 10 forms.
  - fx.snapshot_after_stop(SNAP) == the old literal edit of test_nfs7_chain
    AND of test_nfs7_r6undo (both True, 1093 bytes, differs from SNAP).
    It is in fx.ASSUMED_HELPERS, its docstring says ASSUMED, and both uses
    carry the word. test_assumed_snapshots_are_listed passes.
  - rec.answers() takes no argument; recorded.json rows have exactly
    host, cmd, kind, sha, out, rc, source (test passes).
  - full tools/lab suite, baca09c: Ran 1065, failures=2, skipped=29.
    full tools/lab suite, origin/main: Ran 1045, failures=2, skipped=29.
    The same 2 on both: test_nfs_scripts.HungServer (test_nfs_cost,
    test_run_base_under_home_is_refused). The worker's other 6 (5
    parse_and_lint, rehearse SC2015) need shellcheck, which this VM does
    not have, so they are skipped here on both sides; I cannot confirm
    the count 8, only that head and base fail alike (2 = 2).
  - check_doc_size.py --base origin/main, doc_index.py check -> OK.
  - not run: shellcheck (not in this VM).
BLOCKING:
  tools/lab/nfs7_fakescan.py:943-952 with :916-940 and :113-134. HARNESS_FILES
  is an escape hatch. A write to harness/start|state|step skips the content
  check (`continue` at :952), so a hand-written host answer may be stored
  there: `(self.t / 'harness' / 'state').write_text('FreeBSD hfs-test0\n')`
  is quiet. The only guard left is the leak check on the fakes, and it
  follows one assignment only. Each of these fakes prints that text to the
  host command and the scan reports nothing at baca09c; the same code with
  the file outside harness/ IS reported, at baca09c and on origin/main:
    Python fake:
      with open(T + '/harness/state') as f: s = f.read()  ...  print(s)
      s = open(T + '/harness/state').read(); x = s.strip(); print(x)
      s = ''; s += open(T + '/harness/state').read(); print(s)
      def g(): return open(T + '/harness/state').read()  ...  print(g())
      sys.exit(open(T + '/harness/state').read())
      for line in open(T + '/harness/state'): print(line)
      d['s'] = open(T + '/harness/state').read(); print(d['s'])
    shell fake:
      s="$(cat "$T/harness/state")"; echo "$s"      (quoted assignment)
      s=$(cat "$T/harness/state"); u=$s; echo "$u"
      s=$(cat "$T/harness/state"); case $s in *) u=$s ;; esac; echo "$u"
  How to see it: python3 <scratchpad>/attack2.py tools/lab prints
  "harness=QUIET control=reported" for E1-E8, E11, E15. Also a Python fake
  writing open(T + '/harness/label', 'w') is quiet, against the docstring
  ("a write to another name under harness/ is reported").
  Suggested fix (the worker decides): do not track where harness content
  flows; allow-list its uses. In a fake, a harness read, and every name
  bound from one in any way, may appear only in a comparison
  (==, startswith, `case $v in`, test), in a write to a HARNESS_FILES
  name, or in a log write; any other appearance is reported. And/or check
  what the tests write into harness files (labels only: rec.START, a step
  name), so the store cannot hold an answer at all. Add the forms above
  to the probe as plants.
NON-BLOCKING:
  - Two more quiet forms hide the path and are quiet in the control as
    well, so they are h65's own gap, not this change's:
    `h="$T/harness"; cat "$h/state"` and `cd "$T/harness" && cat state`.
  - The scan itself does not know ASSUMED_HELPERS; the mark is carried by
    the name, the docstring, the list and the chain test. Fine for one
    helper; if more come, let the scan print the uses.
  - The real fakes (FAKE_SSH, FAKE_VMS) use none of the escaping forms; I
    found no hand-written answer in harness/ in the tree. The finding is
    about the scan's promise, not about a present cheat.
Verdict: BLOCKED
```

# Review of the real undo-w3 dry run, round 2 (a55-r6-undo at 3c66688)

```text
Review round r6-undo dry run 2 for task a55
Checks run (worktree of 3c66688, host vm; nothing on the lab was touched):
  - git diff origin/main 3c66688 -- tools/lab -> empty: the tools are
    main's 5ba457f. sha256sum of plan.json = plan.sha256 = 8ad10298...5472;
    nfs7-net.sh c48aa1ee, nfs7-window.sh b74501b9, vms.sh c22bafb3,
    nfs7-rocky.sh 9a524da9, rocky-iormesh-check.sh bdf7f0c1 all equal
    plan.json / round2/artifacts.txt.
  - round 1's files at the top (undo-w3.log, pin-snapshot.txt,
    pin-check.log, undo-w3-components.txt, artifacts.txt, replication.txt)
    are unchanged against main; only README.md, plan.json, plan.sha256
    changed there.
  - python3 -m unittest test_nfs7_r6undo test_nfs7_chain test_nfs7_fixtures
    at 3c66688 -> Ran 36, OK (the readers still read round 1).
  - round2/undo-check.out is byte-equal to the log's lines from
    "f3 state for" to "PASS undo-check" (diff empty).
  - read undo_w3, rocky_start, rocky_start_projected, project_stopped,
    admit_rocky, mem_available, pin_state, run_step (nfs7-window.sh) and
    undo_check, rollback_conf (nfs7-net.sh) against the log.
  - not run: shellcheck (not in this VM); no host command.

1. D4 steps 0-5: MATCH, in order.
   0: no message; r5's facts give conf_sha c101adf1...4c581 and kernel
      5.14.0-741.35.1.el9_9.x86_64, r5's journal has W3, plan slot 5:1.
   1: pin clear (round2/pin-check.log RESULT NOT PINNED), then undo-check:
      slots 0:5:0 and 0:5:1 virtio-net, no third; the three network1 keys;
      journal switch-apply, nic-copy (c101adf1), nic-apply, no rollback;
      switch present, member tap1; "PASS undo-check". That is exactly the
      post-W3 state D4 names, nothing more.
   2: the stop line. 3: the rollback line. 4: admission line and the start
      line. 5: the ssh/kernel/lan-check/boot-check line. RESULT PASS.
2. G1: the rollback line carries --conf-sha c101adf1...4c581. The copy is
   checked first: in the dry run inside undo-check (record = --conf-sha,
   file = record, nfs7-net.sh:353-356); in the apply rollback_conf checks
   it at :273-278, before the Rocky-stopped refusal (:283) and before cp.
   G2: "admission: available 27713719528 bytes" is shown, with the line
   that says how it was projected.
3. O1: NON-BLOCKING, with one condition for the apply (item 5, step 2).
   - The tool computes what the plan and D4 say: M0 + 12 GiB
     (14828817640 + 12884901888 = 27713719528). The plan's premise is
     what is wrong: on f3 Rocky's 12 GiB is mostly not counted as used
     while it runs (free 6.33 GB + inactive 3.15 GB + ARC 5.87 GB = 15.35
     of 16.88 GB physmem with Rocky running). So the projection adds
     12 GiB that is already in M0.
   - The apply does not use the projection. rocky_start with APPLY=1
     reads a real snapshot after the stop and runs admit_rocky on it:
     four guests and foreign VMs stopped, no vmm context, no daemon,
     swap 0, real available >= 13 GiB, retried for MEM_WAIT. So an
     unsafe start cannot pass, and a safe start is not refused.
   - What the over-count can do: forecast "admitted" in the dry run (and
     in a window's W0, plan section 2) when the real admission after the
     stop will refuse. Then Rocky stays stopped, never forced: fail
     closed for memory, but the forecast's purpose ("Rocky is never
     stopped if it cannot be restarted") is not met. undo-w3 --apply has
     no memory gate before the stop; the reviewed dry run is the gate.
   - Here it holds without the +12 GiB: M0 alone is 14828817640 >=
     13958643712 (13 GiB), margin 870 MB, and stopping Rocky can only
     free memory. Hence the condition: M0 alone >= 13 GiB in a dry run
     taken right before the apply.
   - Later fix (not for this apply; plan section 2 and
     rocky_start_projected): project available = M0 + what Rocky's bhyve
     really holds (its RSS), not + 12 GiB; or require M0 >= 13 GiB.
4. O2: cosmetic. project_stopped sets rocky's last field, so
   "Running (51157)" becomes "Running Stopped" and awk rejoins the row
   with single spaces. The projected file is read only by admit_rocky,
   through vm_state_of ($NF = Stopped) and foreign_running (rocky is
   excluded by name). No reader takes a column by position. No test or
   recording reads undo-w3-admission-projected.txt.
5. O3: how the apply must be run. Use sub-folders; do not move round 1
   (that needs reader changes and another review). The driver appends to
   $E/undo-w3.log and $E/pin-check.log and overwrites $E/pin-snapshot.txt,
   so E must not be the top folder. from_evidence and W0's keep check
   look only at docs/lab/results/*/plan.json one level deep, so a
   sub-folder with a copy of the plan is not a second folder for the run.
   From the repo root of a checkout of 3c66688 (tools = plan hashes):
     T=docs/lab/results/20261219-nfs7-r6-undo
     # step 1: the reviewed plan, copied, never re-planned
     mkdir "$T/round3-dry" "$T/apply"
     for d in round3-dry apply; do cp -p "$T/plan.json" "$T/plan.sha256" "$T/homelabfs.bin" "$T/$d/"; done
     sha256sum "$T/apply/plan.json"     # must be 8ad10298dfc62fe84f03c0a41427b36a1dffd620c4e1f681a58114eab8535472
     # step 2: a fresh dry run right before the apply (read-only)
     tools/lab/nfs7-window.sh undo-w3 --run nfs7-20261219-r6 --from nfs7-20261218-r5 --evidence "$T/round3-dry"
     #   go on only if: rc 0, RESULT PASS undo-w3, the same PASS undo-check
     #   line, and the number before "+ 12 GiB" is >= 13958643712
     # step 3: the apply
     tools/lab/nfs7-window.sh undo-w3 --run nfs7-20261219-r6 --from nfs7-20261218-r5 --evidence "$T/apply" --apply
     # step 4: prove round 1 is untouched, keep B7's folder guard at the top
     git diff --exit-code 3c66688 -- "$T/undo-w3.log" "$T/pin-snapshot.txt" "$T/pin-check.log" "$T/undo-w3-components.txt" "$T/artifacts.txt" "$T/replication.txt" "$T/plan.json" "$T/plan.sha256"
     cp -p "$T/apply/journal" "$T/journal"   # top folder then refuses W0-W9 for r6 (undo_free reads $E/journal)
     # step 5: commit without the binaries (.gitignore covers *.bin only one level deep)
     rm "$T/round3-dry/"*.bin "$T/apply/"*.bin    # inside the repo; or git add the files by name
     git add "$T/round3-dry" "$T/apply" "$T/journal" "$T/README.md"
   If the apply stops, keep everything as it is (failed resources are
   preserved) and report; do not rerun in the same sub-folder.
6. The 5 'read' rows: fit to move into the recordings.
   - Commands equal the list rows byte for byte (rows 12, 13, 14, 138,
     139 of nfs7-unrecorded.txt, state "r5 end (r6-undo dry run,
     2026-12-19)"), stdin SHA prefixes bdf7f0c132a4 and c48aa1ee682d
     equal the tools.
   - undo-check (rc 0, round2/undo-check.out) and the iormesh check
     (rc 0, round2/undo-w3-iormesh.txt) have the driver's own output.
   - true (rc 0, empty), who (rc 0, empty) and test -e (non-zero, empty)
     follow from the driver's control flow in undo-w3.log, which is the
     primary source. Only test -e's exact rc 1 rests on the hand repeat
     of 08:32:22Z, for which no raw transcript is committed.
BLOCKING: none
NON-BLOCKING:
  - O1's later fix above; W0's rule in plan section 2 has the same premise.
  - host-answers.txt: name the driver's control flow as the source for
    rows 1, 2, 4 and say that rc 1 (not just non-zero) is from the hand
    repeat. In the recording, round2/undo-w3-iormesh.txt has a time line
    and a process count that will differ in any later read.
  - pin_state treats any non-zero rc of the f3 `test -e` as "no marker",
    an ssh failure (255) included. The snapshot over the same ssh one
    line before succeeded, so not a finding for this run; worth a look
    in the next tool change.
  - The README's round-2 table says the byte copy "was checked in
    undo-check": true; the log has no separate "PASS byte copy" line in a
    dry run, the SHA is in the PASS undo-check line.
Verdict: PASS (the --apply may run as specified in item 5, steps 1-5)
```
