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
