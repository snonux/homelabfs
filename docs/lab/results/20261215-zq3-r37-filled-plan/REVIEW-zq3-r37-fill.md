# Fill review for zq3-r37 (Fable 5.2, effort medium)

The reviewer was a local agent on 2026-12-15, reviewing fill commit
`d3224530` + `.gitleaksignore` `5f8e7d5f`. The harness refused it a
report file, so the orchestrator filed this condensed copy of its final
message.

**Round 1 verdict:** GO AFTER B1 (text only; no pin, helper, tarball or
candidate moves).

**Fix commit `31d9440b`, by the orchestrator:** B1 and N1, plus removal of a stray `sh/__pycache__` (the reviewer's test import wrote it) that made `p10-dryrun` refuse the fill. **Delta check: PASS** (Fable 5.2; every T11 statement caveated, N1 true, nothing pinned moved, no executable line changed). One sibling prose sentence in Phase 2 (daemon "new bytes, qualifies it for the first time") was fixed in the review commit. **GO-READY.**

## BLOCKING (round 1)

- **B1: the T11 claim overstated the evidence.**
  - Where: the fill README, run-sheet (two places) and `pins.json` (two
    places) said r36's "T1-T4, T6, T8 and T11 passed".
  - Why it is wrong: `main` now carries the w25 caveat. T11's EACCES
    refusals may have been the blocked guest's own, so whether T11's
    probe reached the host is unproven.
  - Fix: the caveat is now next to every such statement.

## RUN-DAY items (binding for the operator)

- **D1: T7 run line's tool timeout must be 420-600 s, no more.** T7 is
  charged 615 s. A 900 s wait after a T7early GO at +1624 s would put
  `gbudget T9` at +2534 s, which is STOP: Phase 11 follows and T9-T11 are
  lost.
- **D2: expect T7 to fail at w0's start on this kernel.**
  - Cause (task a25): the kernel has no CONFIG_BPF_SYSCALL and no
    CONFIG_CGROUP_BPF, and CONFIG_CGROUP_DEVICE is unset in the staged
    config.
  - Expected outcome: `t7_pass` false with "w0 exited before ready".
  - That is a T7 finding: T6 is unrun, then T9.
- **D3: podman/crun stderr stays on Rocky.** `t7-pod.json` holds only the
  failures list. The stderr is in
  `/var/tmp/hfs-zq3-zq3-r37/pod/evidence/{w0,w1}.stderr` and
  `verdict.json`. Read it read-only after Phase 12, on stock Rocky; do
  not improvise a line in the window.
- **D4: after `t7_pass` True, also read `jf $E/t7-pod.json cleanup`.**
  `t7_pass` is set before cleanup. True together with `cleanup.error`
  means the containers or payload were not removed: record it as a
  finding. T6 may still run.
- **D5: a T7 run line that ends by tool timeout or interruption** may
  leave `pod_fixture.py` and its containers running (workload deadline
  240 s). Note in the run log whether T7 had ended before T9's ARM, and
  read an unexpected T9 classification against that.
- **D6: T11.** Record the errnos, and report T11's result with the w25
  caveat. The vacuity flag only looks for EHOSTDOWN.
- **D7: carried items.**
  - R1-R8 of the r36 review, and R36-2 is known at T9.
  - The run-day comparison must give rc 0 before Phase 0b.
  - Phase 5 must pass by 21:25Z.
  - Any Rocky restart or f3 reboot means a new fill.

## NON-BLOCKING

- **N1:** two sheet sentences said daemon `dd18f811` never ran on f3.
  Fixed: it was first qualified in zq3-r36.
- **N2:** some table-order text is stale (sheet 608, 621, 6582). The live
  rule at 5899 is right.
- **N3:** `pins.json` `rocky_authorized_keys` mtime still gives zq3-r34's
  value. No gate reads it.
- **N4:** "t7_pass True (containers and pod payload removed)" is inexact;
  see D4.
- **N5:** text3 and text4 default to `scratch/sheet/draft.md`, not
  `run-sheet.md`. The two are identical.
- **N6:** the README's grep accounting covers only the public files. The
  reviewer grepped the rest of the fill and found no executable hit.

## Per-check results (summary)

1. **Digests:** PASS.
   - `refill_r37`: 45 entries, 0 mismatches.
   - 391 of the 479 hash values match local files; the rest are host
     facts or history.
   - `hpin` (26) and the Phase 0 list (14) match the files.
   - Tools diff `2eb1b46d..fe4079d5`: t25's five files only.
   - Prebuilt prep and signer: `vcs.revision=1a3236fd`, byte-equal to
     r36's.
2. **Helpers:** PASS (24 helpers, 0 findings; `requests` pass).
3. **Sheet:** PASS.
   - f3-csh-lint rc 0.
   - p10-dryrun: 43 lines, first line `gbudget T7early`.
   - Step-8 gate: 6 restore places, all gated.
   - text3 and text4 OK.
   - No executable hit for old run IDs or old values.
4. **T7-early order:** PASS. Every worst-case path stays inside the guard
   and reaches Phase 11 with the 300 s reserve (see the table below).
5. **T7 lines:** no blocking defect found by reading. A container left
   running is handled by the normal unmount and the guest poweroff (no
   force); see D2-D5.
6. **Safety:** PASS, unchanged from r36.
7. **Facts:** PASS.
   - Rocky: PID 32615, boot `2b65781e`, kernel 741.35.1, dnf #80.
   - f3: fdescfs 30, fusefs 31, swap 0.
   - The Phase 0b `pre` line names 32615.
8. **Secrets:** PASS. gitleaks rc 0. The three ignore entries are the
   `observer_key.py` digest.
9. **Tests:** PASS.
   - retained9p: 574 OK.
   - tools/lab: 669 OK.
   - budget tests: 44 OK.
   - gate tests: 28 OK.

## Worst-case walk (r36 timings, T4 ends at +1447 s)

| Case | Path | Ends |
|---|---|---|
| T7 615 s, pass | T6late STOP, then T9 GO | +3072 (limit 3300) |
| T7 315 s, pass | T6late GO, then T9 GO | +2974 |
| T7 uncertain, 615 s | T6 unrun, then T9 | +3072 |
| T7 fails fast | T6 unrun, then T9 | +2577 |
| T7early STOP at +2330 | Phase 11 | 1260 s of guard left |

## Lines that have never run

| Line | Risk | If it fails |
|---|---|---|
| `pod_fixture.py run` on the test kernel | **high, failure expected (a25)** | T7 finding, T6 unrun, T9 |
| w1's `container:` argv, the `/etc/mtab` label | unknown | T7 finding |
| T9 after a T7 whose containers are still running | unknown (D5) | read T9's classification with care |
| Phase 11 with a leftover container | low | slow unmount or poweroff, no force |
