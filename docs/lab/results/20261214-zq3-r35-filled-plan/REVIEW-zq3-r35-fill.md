# Fill review for zq3-r35 (Fable 5.2, effort medium)

Reviewer: a local Claude Fable 5.2 sub-agent at effort medium (docs/Direction.md
"Model choice for stuck work": T2 is stuck, so the r35 fill reviewer is Fable).
It reviewed branch `zq3-r35-fill1` at pin 1a3236fd, fill 7e90ccb5 and
.gitleaksignore b7b8abd6 (base main 5ecabfd8), read-only, with no host
contact. The review ended about 20:40Z on 2026-12-14. The harness refused
the reviewer's own REPORT.md write, so the orchestrator recorded this copy
from its final message.

**Verdict: GO AFTER one text fix (B1).** B1 is fixed in 0d6b09c5. The
reviewer stated that its verdict holds for exactly that substitution, with
no further review round needed.

## BLOCKING

**B1 (fixed in 0d6b09c5).**
- Run sheet lines 682, 691 and 708 named `zq3-r34` paths (the R30-1 class).
- Line 682 is the abort-path removal of the observer key. Followed as written, it would have left r35's observer private key on f3.
- Lines 691 and 708 pointed the restore check at r34's restoration summary.
- After the fix:
  - `f3-csh-lint.py run-sheet.md session.sh` rc 0;
  - `p10-dryrun.py run` pass, 43 lines, no findings;
  - step-8 gate: 6 restore places, 0 ungated;
  - the private and public sheets are identical.

## Run-day items for the operator

- **R1.** The run cannot be on 2026-12-14, because the N1 gate closes at 21:25Z. On the run day, follow the README order:
  1. stamp;
  2. Phase 0;
  3. `scratch/runday-compare.sh` plus `runday-diff.py`, which must give rc 0;
  4. Phase 0 again.
- **R2.** With dnf #80 or later, `n1-gate.py phase1` exits 3 and the run stops before Phase 1a.
  - If nothing pinned changed, only the README's small reviewed update applies.
  - A `kernel*` package means a clean Rocky reboot and a new fill.
  - Both need a review before the run.
- **R3.** `git diff --stat 1a3236fd <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window` must be empty, or tests and docs only. At c15bb8f6 it is: d25 touches only README.md and internal/transport. `go list -deps` shows that no cmd/ binary and not the controlledruntime test link internal/transport or internal/emergency.
- **R4.** Phase 11 step 9 is at line 5959. Line 682 is the note form; since B1 it names zq3-r35.
- **R5.** If a post-release OBSERVE in T1-T4 fails or is killed, do not run the `RT=obs-CASE-post-release` line as if it had passed (N1). Record the failure as a finding, keep the pre-release OBSERVE and continue with the next case's own baseline OBSERVE.
- **R6.** In Phase 9 the operator must read the `pgrant p9-virt-use-nfs` result: `virt_use_nfs --> on` is required, and if it is off the run stops (N3).
- **R7.** Read every `gbudget` verdict. The new release-evidence lines use most of 725's margin (N4), and T7 yields to T9 on a STOP.
- **R8.** A second Phase 1 attempt uses the `-2` output names from docs/lab/Run-sheet-passes.md, never `--output $E/p1-rehearsal` again (N2).

## NON-BLOCKING

- **N1.** No rule covers a failed post-release OBSERVE; R5 is the operator rule.
- **N2.** A second Phase 1 attempt would reuse the dispatch leg's fixed output names; R8 is the operator rule.
- **N3.** `p9-virt-use-nfs` is granted but nothing later requires it; R6 is the operator rule.
- **N4.** The budget margin is thin: worst case +120 s per case against 90 s slack.
  - The reviewer's estimate puts the T7 gate at about launch+1550 s, against a latest start of 1624 s.
  - In the all-maximum row T7 yields, and T9 has about 86 s left.
- **N5.** Rule 2 for reading the release evidence cannot be applied as written. `Recent` holds at most 8 entries, newest first, without times. Instead, compare the `Allocated` and `Recent` numbers between the OBSERVEs before and after the release. This affects analysis only; the raw OBSERVEs are kept.
- **N6.** The `rocky '…'` release-evidence lines have no hard timeout. ServerAlive 15 s × 8 bounds them at about 120 s each.
- **N7.** `p10-dryrun.py` starts at `gbudget T6`, so it covers neither the T1-T4 release-evidence lines nor the Phase 9 SELinux lines.
- **N8.** Placing the dispatch leg before `memgate` (the worker's deviation) is right: after `memgate` it would break `p1ok`'s 900 s pass age.
- **N9.** The worker's `controlledruntime` `-race` run hit go test's 10-minute default timeout; the orchestrator reran it with a longer timeout. Separately, `test_fill_delta` fails only in the snapshot, which has no `.git`.
- **N10.** gitleaks is clean from the branch tree, which carries `.gitleaksignore`. The five ignored fingerprints are recomputed file digests: libvmmapi.a, libvmmapi_pie.a, and observer_key.py three times.

## Checks the reviewer ran (summary)

1. **Digests:** 178 distinct digests traced across 23,703 hashed files, with no mismatch.
   - The package manifest 9d4d5af8 covers 194 entries, all matching the tree.
   - The kernel and exporter reuse is valid: their sources are unchanged between e3440e6 and 5ecabfd8.
   - Two builds of the daemon dd18f811 are byte-identical.
   - All 35 staged files match an independent source.
2. **Helpers:** `fill-helper-pins.py check` gives 24 helpers, 4 pins, 0 findings. `requests` passes.
3. **Sheet:**
   - lint rc 0;
   - all six restore lines are gated by `pneed p11-unmounted`;
   - the R30-1 hunt found only B1.
4. **New r35 lines:** read adversarially, with nothing blocking.
   - The rehearsal legs match Run-sheet-passes.md.
   - The jq paths match the Go structs and r34's OBSERVE JSON.
   - The T10 regex matches patch 0004.
   - T7 is gated by `gbudget` and `budgetok`.
5. **Budget:** it fits (see N4). 33 budget tests OK.
6. **Safety:** each AGENTS.md rule has lines that guarantee it.
   - Rocky stops cleanly only; there is no forced power-off.
   - The hfs-test guests are never started.
   - No f2, zrepl or production line exists.
   - The observer key is removed by literal path.
   - Rocky returns to its stock kernel 741.34.1.
7. **Facts:** consistent across session.sh, the sheet, the README, `n1-gate.py` and `runday-diff.py`. The N1 window is enforced in code at Phase 1 and Phase 5.
8. **Secrets:** clean (see N10).
9. **Tests:**
   - tools/lab: 658 OK;
   - retained9p: 568 OK;
   - p10-dryrun: pass;
   - the worker's suite logs are all rc 0.
10. **Obligations 1-8:** all present.
11. **High-water mark:** T1-T4. It moves only if T6 or a later case passes and is released.

The reviewer could not verify:
- anything that needs f3 or Rocky;
- three canonical-form digests;
- a key-named facts file, by rule.
