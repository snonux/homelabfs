# Refresh review for zq3-r35 (Fable 5.2, effort medium)

The reviewer was a local Claude Fable 5.2 sub-agent at effort medium, the reviewer docs/Direction.md
assigns to stuck work. It reviewed branch `zq3-r35-fill2` at a91f7035 on 2026-12-15 at about 06:05Z.
The review was read-only, with no host contact. The harness refused the reviewer's own report
file, so the orchestrator recorded this copy.

The refresh follows dnf #80 (2026-12-15 00:55 EET), which installed kernel 741.35.1, and the
orchestrator's clean reboot of Rocky at 05:30:52Z. Rocky came back on boot fe834313 with bhyve
PID 27. The candidate 9d4d5af8 is unchanged.

**Verdict: GO-READY. BLOCKING: none.**

## Run-day items
- The facts are from 05:32:44Z. A Rocky restart, an f3 reboot or dnf #81 before the run sends
  the operator back to the README table. The pinned values are PID 27, lstart
  `Tue Dec 15 05:30:56 2026`, boot fe834313 and UEFI vars d37b2504.
- Phase 5 must start by 21:25Z on 2026-12-15. After 22:55Z the stamp moves and #81 may
  appear; the gate then says STOP and a reviewed update is needed.
- f3 `active_based` was +0.29 GB above the Phase 6 bar when the facts were read; Phase 6 decides.
- origin/main was ahead of the branch base 53e26984; `git merge-tree` reported a clean merge.

## Non-blocking
1. In the private `scratch/text3-tests.py:188` (not pinned), the refresh comment was inserted in
   the middle of the `rules` tuple, so four strings were no longer asserted. Restored, they pass
   15/15 on the published sheet and README. This has no effect on the run.
2. In `run-sheet.md:1932-1956` ("New for zq3-r35"), the first fill's "Re-pinned" and
   "Unchanged" bullets are not marked superseded. The "Refresh 2026-12-15" section above them
   holds the current values, and no command or expectation uses the old bullets.
3. Three private generators (build-stage.sh, derive-templates.py, make-pins.py) changed to
   regenerate the pins. Their new hashes are in pins.json `fill_helpers` and match.
4. The default README path in text3-tests.py is still the first fill's worktree. The reviewer
   ran it with R3_README set.
5. runday-diff.py's broadened short-PID pattern hides nothing. The reviewer applied 21
   mutations, covering PID, boot, kernel, grub, modules, swap, dnf, UEFI, f3 ssh and iom VMs,
   and each gave rc 1.

## Checks (all PASS)
- **Scope:** only the files the run-day refresh table names, plus the three generators and the
  ported tests.
- **Digests:** 12 recomputed and equal. Within the two tarballs only the argv record and the
  kernel plan differ.
- **Values:** agree everywhere. The old values appear only as history.
- **Phase 12:** restores stock 741.35.1. The test kernel is never made Rocky's default.
- **runday-diff.py:** the 05:29Z comparison gives rc 1, the 05:43:37Z one gives rc 0.
- **Re-run checks:** f3 lint rc 0; step-8 gate 6/0; p10-dryrun pass (43 lines); fill-helper-pins
  check and requests pass; gate-tests 28 OK; text3 15 OK and text4 12 OK; the private and public
  copies are equal.
- **N1 gate:** FACTS_TOP #80 allows the run from 23:30Z on 12-14 to 21:25Z on 12-15. dnf #81
  stops it.
- **Secrets:** gitleaks reports no leaks.

The reviewer did not open or hash the akeys facts file, by rule.
