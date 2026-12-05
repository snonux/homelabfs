# zq3-r29 run inputs (2026-12-05, DRAFT)

[Run sheet (draft)](run-sheet.md) · [Run plan](../../zq3-run-plan.md) ·
[Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r28 fill](../20261129-zq3-r28-filled-plan/README.md) ·
[zq3-r28 record](../20261130-zq3-r28/README.md)

**This is a draft, not a fill.** The sheet carries every procedural change
since zq3-r28, but **148 `TODO-R29(...)` markers** stand where a value needs
the r29 candidate or the r29 facts. Neither exists yet (see
[Blocked](#blocked)). There are no `pins.json`, `facts/`, plans or staging
tarballs. Nothing here may be reviewed as a fill or run. **No authority
follows from these files**; r29 needs a finished fill, its review and
Paul's GO.

Base: `main` `66841e5`. The sheet is generated from zq3-r28's by the
private `make-sheet29.py` (fill `scratch/sheet/`), with the r28 method:
exact block edits first, then hand edits that must each match once, then
the r28 to r29 substitutions. Every hash of a zq3-r28 fill or package file
becomes `TODO-R29(pin <file>)` until the r29 file exists; then the same
script writes the r29 hash.

## Blocked

1. **Daemon and window artifacts: the FreeBSD cross sysroot is gone.**
   `daemon.py` and `build-fdescfs-window-artifacts.sh` need the captured f3
   sysroot and its `freebsd-cc` wrapper under
   `/home/paul/tmp/codex/hfs-r24-20261105-0h1d6esn/` (capture
   `c16fdc1c…`, 3,109 files). That directory no longer exists on the
   workstation (only `inputs/sysroot.json` and the capture record survive in
   old packages). Rebuilding it means a read of those files from f3, which
   this step was not cleared for. If f3's base system changed since
   15.1-RELEASE-p2, the capture hash, and with it the package's sysroot
   record, changes too.
2. **Native exporter: br4 changed the owned `hfs9p.c`**, so the exporter
   must be rebuilt. Every exporter so far was built **on f3** under
   `native_guard.py` (unprivileged, 1 CPU, 512 MiB, a fresh root under
   `/var/tmp`, r21 method). That writes on f3 and uses its memory while
   Rocky runs. It is not read-only, so it was not done.
3. **Facts: f3 is in use by another session.** At 14:25Z and 14:30Z,
   read-only `vm list` showed a VM `backuprestoretest` Running (PID 19372,
   1G, not HomelabFS, not iormesh) beside `rocky` (PID 53863); `/dev/vmm`
   held both. iom1-3, freebsd and hfs-test0-2 were Stopped. The Phase 0/1
   fact batch was not run.

Without 1 and 2 there is no candidate, so no kernel plan, bundle, argv
record, bootstrap plan, staging trees or pins.

## What changed since zq3-r28

- **8r4** (`1ff0e7f`): a closed completion package returns its unused
  slots (guest, R28-1).
- **9r4** (`b5383cd` and reviews): the lock probe always tries to write its
  report (R28-2), and `check-lock-report.py` decides. The sheet's T6 and T8
  lines are now [9r4's](../../Guest-lock-probe.md#run-sheet-lines-9r4),
  with their result tables; T6 is never rerun, and uncertain stops T7-T11
  and T8.
- **aq4**: the provider WAIT keeps polling during its nested release (a
  harness fix; the r28 evidence's open `provider` gap).
- **jt4**: the host recycles a process's lock owner and close sequences at
  an OK `PROCESS_EXIT` (daemon).
- **kt4/et4**: prepaid cleanup units (7 slots, 2 Received, 3,085,797
  bytes), a per-mount overflow pool, a 48-claim guest window, a host window
  of at least 49, and per-mount floors of 128 slots, 25 Received and
  171 MiB ordinary bytes (two mounts: 512, 100, 342 MiB; control 280 MiB).
  Fail-closed retention (Paul). **The committed runtime spec is above every
  new floor** (`reservations` 1024, `received` 256, 512 MiB each; host
  window min(128, 68,157,440 / 1,310,720, 6,815,744 / 131,072) = 52), so
  `hfs-runtime-prep` accepts it unchanged. The sheet's limits, estimates
  and memory floors (`memgate`, Phase 5/6) are f3 host memory and guard
  budgets, which et4 does not change, so none moves. New in the sheet: the
  run plan's et4 charge-line rule (no case fills the lane or window on
  purpose, so `charge still failed after the retry` and `claim window
  full` are findings anywhere), the `DESCRIPTION_RELEASE`/`FORGET`/
  `process-exit failure` block lines, and the per-case claim and
  `processes` counts in the run log.
- **at4**: bounded guest PATH tokens (patches 0002 and 0003).
- **br4**: the exporter answers `UNAVAILABLE` for an inner refusal; Phase
  11 step 1 uses `evtar`, `evcheck` and `evretry` (`launch` first).
- **lq4**: all 58 sheet edits of
  [Run-sheet passes](../../Run-sheet-passes.md) applied, each to exactly one
  line (the generator stops otherwise), and the pass session functions
  added to the private `session.sh`.
- **The module path moved** to `git.buetow.org/homelabfs` (`daemon_cgo.py`
  checks it); this changes the daemon's build info.
- **Run ID `zq3-r29`**, guard root `/var/tmp/hfs-20261205-zq3r29-fdq`,
  private fill `/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-fill`.

## 1u4 and Phase 11 step 1a (coordinator, 2026-12-05)

1u4 (`0ae080a`, in review, **not merged**; this draft is not rebased on it)
makes `evretry` print `no-retry-needed` only after `complete: true` and
`archive-check.py` exit 2 on an internal error. Its remaining gap is closed
here: step 1a's fence no longer reads `$(ls $E/f3-evidence.tar
$E/f3-evidence-2.tar …)`.

- **`evpick NAME`** (session.sh, new): prints `$E/NAME.tar`, or else
  `$E/NAME-2.tar`, only if that copy is a regular file, not a link, and
  `sheet-pass.py check` finds its own `NAME.check.json` with `complete:
  true` and `archive` exactly that path, written in this Phase 1 attempt.
  Otherwise it prints nothing, says `unchecked` and returns 1.
- **Step 1a** gets a new first line, `evpick f3-evidence >
  $E/p11-fence-archive.txt; echo rc=$?`, and the fence line itself runs
  `$(evpick f3-evidence 2>/dev/null)` again, as `pneed` checks again on its
  own line. With neither copy complete, the run log says `fence archive:
  unchecked`, and `p11-fence.json` covers only `runtime.stderr`, the owner
  snapshots, the OBSERVEs and the bootstrap calls. Like every Phase 11
  line, nothing stops the cleanup.
- **Tests** (private `scratch/evpick-tests.py`, 11, no network, real
  `sheet-pass.py`, the draft's exact lines with a stand-in `p11-fence.py`):
  **red first with br4's line: 7 of 11 fail** (an unchecked, incomplete,
  linked, older-attempt, malformed or other-path report still put the tar
  on the fence's command line); with the draft's lines all 11 pass.
- **TODO-R29(1u4):** when 1u4 merges, the session's `evtar`/`evcheck`/
  `evretry` are replaced by its text and the snapshot moves to the new main.

## Open question for Paul: the Phase 3 pod digest

**Should a pod manifest digest other than the predicted one be a hard
stop?** Not decided here; the draft keeps zq3-r28's behaviour.

- **Now** (sheet, Phase 3 block 1): `PM=$(jf $E/p3-pod-manifest.json
  manifest_sha256); echo "$PM"` with the comment "expect `34a71569…`;
  explain any other digest before build", then lq4's `pneed p3-hash &&
  rocky "… pod_fixture.py build --run-id zq3-r29 --expect-manifest-sha256
  $PM"`. The prose after the block says a different digest "is not a
  failure but must be explained … before `build`". lq4 left it as an
  operator check because a gate changes the operator's task
  ([Run-sheet passes](../../Run-sheet-passes.md#lines-left-as-operator-checks)).
- **As a hard stop** it would be three edits in that block: write `PM` to
  a new file (`…; echo "$PM" > $E/p3-pm.txt`), add `pgrant p3-pod-digest
  lines $E/p3-pm.txt 34a71569f126ebeaa838a26788e75e1144b4d927228a4c9461940eb1fb2f46c4`,
  and prefix the build line with `pneed p3-hash p3-pod-digest &&`. The
  prose would change from "explain, then build" to "stop: no build, `PM=skip`
  and T7 unrun, or a new fill with a new prediction". The cost: a harmless
  rootfs change after a dnf run would cost T7 for that run.

## Checks so far

- **Candidate:** only the guest kernel is building (two builds at the same
  O path, `prepare.py` from the cached archive `4f3c00db…`, `kernel.py`
  under 4G/2-CPU scopes, from a clean worktree at `66841e5`). No result is
  recorded here yet.
- **lq4/br4 tests on `66841e5`** (no network, 2G scope):
  `test_sheet_pass*.py` 63 OK, `test_evidence_archive.py` 13 OK.
- **Generator:** all 58 lq4 entries and the br4 entries matched exactly one
  line; the 9r4 lines replaced zq3-r28's T6 and T8 lines; every hand edit
  matched once.
- **Not run:** zq3-r28's private text tests (15 + 12). They test the
  finished r28 sheet (one of them asserts that a failed check does *not*
  block a later line, which lq4 reverses), so they need porting against a
  finished r29 sheet, not this draft.
