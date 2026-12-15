# Fill review for zq3-r36 (Fable 5.2, effort medium)

The reviewer was a local agent on 2026-12-15, reviewing fill commit
`cb7f6d61` + `.gitleaksignore` `ef5c8e03`. It could not write a report
file (the harness refused it), so the orchestrator filed this copy of its
final message, shortened where marked.

**Round 1 verdict:** GO AFTER B1 and B2 are fixed and the delta is checked
(text only: three sheet lines, one `pins.json` sentence, one D1 sentence;
no pin, helper, tarball or candidate moves).

**Delta check (fix commit `cc8ead85`, by the orchestrator):** PASS. The
fill is GO-READY, with run-day items R1-R8 unchanged.

## BLOCKING (round 1, both fixed in `cc8ead85`)

- **B1: an executable line named zq3-r35's preserved tree (R30-1 class).**
  - Where: `run-sheet.md:699`, the zq3-r5 execution notes' key-deletion
    line; lines 708 and 725 had the same fault in two restore-summary
    paths.
  - Why it happened: the generator `make-sheet36.py` treated the notes as
    history and skipped them when renaming.
  - Effect: on a Phase 4/5 abort after the observer key is enrolled, the
    line would run a root `rm` in r35's evidence tree, and r36's observer
    key would stay on f3.
  - Fix: all three lines now name zq3-r36.
- **B2: two false statements.**
  - `pins.json` `r36_changes.review_notes` claimed a `pneed
    p9-virt-use-nfs` on T7's upload line. There is a comment there, not a
    `pneed`.
  - The D1 note claimed that no stop leaves f3 without its modules. A stop
    after `setup` and before Phase 4 block 5's fusefs `kldload` takes
    block 7, which leaves fusefs unloaded. The note now says so, and says
    to run "f3 modules on an early stop" after block 7.

## RUN-DAY items (binding for the operator)

- **R1 (Phase 3 `PM` is a prediction):** if Rocky prints anything other
  than `4591e6a2…` (83 entries), stop before the `build` line and explain
  why. Nothing enforces this. Rocky is still running at that point, so
  the stop is clean.
- **R2 (Phase-1a block 2 is for stop paths only):** in a passing run,
  Phase 4 block 2 would refuse ("fdescfs module present"). `| tee` hides
  kldload's exit status, so judge by the final `kldstat`.
- **R3:** a `p1ok` without GO on the second unload, after the first
  unload ran, is also a block-2 path. Line 3239 names only Phase 12
  block 3.
- **R4:** Phase 9 must print `pass p9-virt-use-nfs` before T1.
- **R5:** an `rh-selinux.json` verdict of `unavailable` is expected
  (`seinfo` is not installed).
- **R6:** w1's `--network=container:` argv, and the `/etc/mtab` link's
  label under enforcing SELinux, are first seen in T7.
- **R7:** carried from r35: a failed post-release OBSERVE keeps `RT`;
  read every `gbudget` verdict; a second Phase 1 uses the `-2` names.
- **R8:** run the run-day comparison before Phase 0b (rc 0 required).
  Phase 5 must pass by 21:25Z.

## NON-BLOCKING

- **N1:** `bundle/generation.json` also moved (`6d9ecd8a…` → `107f5625…`,
  fresh volume) but is not listed in `refill_r36`. The Inputs table has
  the right value.
- **N2:** `gate-tests.py` labels say "the real 05:32Z records", but the
  files it reads are the 07:33Z facts.
- **N3:** `budget-tests.py` and `gate-tests.py` write into the fill's
  `scratch/`, so they cannot be rerun read-only.

## Per-check results (summary)

1. **Digests:** PASS.
   - `refill_r36`: 43 entries, 0 mismatches.
   - Sheet, `session.sh` and README: 41 hash/path pairs, 0 mismatches.
   - `pins.json`: 339 values, 0 name mismatches.
   - `tools/` diff 1a3236fd..2eb1b46d: only h25's four files.
   - No command links `internal/replication` or `internal/transport`.
   - The predicted pod digest `4591e6a2` was reproduced with the snapshot
     fixture.
2. **Helpers:** PASS. `check`: 24 helpers, 0 findings. `requests`: pass.
3. **Sheet:** PASS after B1.
   - `f3-csh-lint` rc 0.
   - `p10-dryrun` rc 0, 43 lines, 0 findings.
   - R30-1 grep: the only executable hit was line 699.
   - Staging prefixes are new; the volume and enrollment are fresh.
4. **Changed lines:**
   - module ids 29/30;
   - Phase-1a block 2 is tcsh-safe, loads only a missing module, and the
     stop paths name it (gaps R3 and B2);
   - Phase 3 pod leg, SELinux `unavailable`, R10-2 m1 `3879ed6e`, and
     R5-R8 are present.
5. **Safety:** all present, unchanged from r35.
   - Rocky is stopped and started only by normal means, and comes back on
     the stock 741.35.1 kernel.
   - No line names the hfs-test guests.
   - No disk-overwriting line; no f2 or zrepl line.
   - No forced unmount.
   - Failure paths preserve resources.
6. **Facts:** PASS.
   - Rocky: PID 27, boot fe834313, 741.35.1, dnf #80.
   - f3: modules 29/30.
   - The N1 gate is enforced (gate tests 28 OK).
7. **Secrets:** PASS. gitleaks rc 0. The three new ignore entries are the
   `observer_key.py` source digest `b941600d…`.
8. **Tests:** PASS.
   - retained9p: 574 OK.
   - tools/lab: 658 OK.
   - text3: 15 OK; text4: 12 OK.
   - gate: 28 OK; step 8: rc 0.
9. **Obligations:** all landed, apart from B1 and B2 (now fixed).
10. **High-water mark:** T1-T4, which is true.

## Lines that have never run

| Line | Risk | If it fails |
|---|---|---|
| Phase-1a block 2 | low | modules stay unloaded; recorded |
| Phase 3 pod preflight with h25's argv | medium | clean stop before `select` and `stop-rocky` |
| Phase 3 `build` with the 83-entry manifest | medium | clean stop |
| Phase 3 blocks 4-5, the Phase 4 phase-probe leg | medium | clean stop, Rocky running |
| Phase 4 step 1a, daemon `dd18f811` | medium | clean stop |
| Phase 9 SELinux pass, T6 onward, T7's w1 argv | unknown | case findings |

## Not verified

- Key files were not opened (by rule).
- 25 digests of host binaries could not be checked locally.
- Rocky's real pod digest and podman's behaviour with the fixed argv need
  the host.
