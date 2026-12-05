# zq3-r29 run inputs (2026-12-05, DRAFT)

[Run sheet (draft)](run-sheet.md) · [Run plan](../../zq3-run-plan.md) ·
[Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r28 fill](../20261129-zq3-r28-filled-plan/README.md) ·
[zq3-r28 record](../20261130-zq3-r28/README.md)

**This is a draft, not a fill.** The sheet carries every procedural change
since zq3-r28, but **142 `TODO-R29(...)` markers** stand where a value needs
the finished r29 candidate (pins, kernel plan, bundle, argv record) or a
decision on the facts below. There are no `pins.json`, plans or staging
tarballs yet. Nothing here may be reviewed as a fill or run. **No authority
follows from these files**; r29 needs a finished fill, its review and
Paul's GO.

**Build commit: `main` `a6f9af8`** (1u4 merged). The branch is rebased on
it; the clean build worktree, the daemon and window builds, the private
tool snapshot (`$S`) and `session.sh` all come from `a6f9af8`. The guest
kernel was built from `66841e5`; `66841e5..a6f9af8` touches only
`docs/lab/Run-sheet-passes.md`, `tools/lab/archive-check.py` and its test,
none of them a kernel input, and the kernel package records no commit.
The sheet is generated from zq3-r28's by the private `make-sheet29.py`
(fill `scratch/sheet/`), with the r28 method: exact block edits first,
then hand edits that must each match once, then the r28 to r29
substitutions. Every hash of a zq3-r28 fill or package file becomes
`TODO-R29(pin <file>)` until the r29 file exists.

## Status (2026-12-05, after the r3 exporter build)

- **Candidate `f4669d5f…`** was assembled from main `3564a52` (4u4
  merged; the branch is rebased on it) and admitted. See
  [its evidence](../../../../tools/integration/artifacts/evidence/xz3-20261205-r29/README.md).
  The exporter build under 4u4's guard passed in f3 root r3. f3 work
  ended at 15:35Z.
- **Facts `20261205T153525Z`** (read-only; `vm list` showed only rocky):
  - Rocky runs `5.14.0-741.29.1.el9_9`, which is also the default and
    `saved_entry`; `next_entry` is empty, and no reboot is needed. So
    **`STOCK` is 741.29.1**.
  - The newest dnf transaction is #75.
  - Rocky PID 21505, started `Sat Dec  5 15:18:59 2026`.

  The earlier facts `20261205T144650Z` (kernel split) were moved aside.
- **Still open, not in these commits:**
  - writing the facts and pins into the sheet;
  - the repository pins that admit `f4669d5f`;
  - the bundle, argv record, kernel plan, window plan and staging;
  - the guest suites and gates, which are running under the harness lock.

  The placeholder count below is still the draft's.

## Earlier blockers (history)

1. **Native exporter: the guard refused for lack of free memory on f3.**
   br4 changed the owned `hfs9p.c` and `hfs9p.h`, so the exporter must be
   rebuilt (recipes unchanged, `native_guard.py` `34ddf37c…`). Paul
   approved one guarded build (2026-12-05, via the coordinator). It ran
   the second r21 build's scripts with root
   `/var/tmp/hfs-xz3-20261205-r29-r1`, pinned to Rocky PID 53863 (start
   `Mon Nov 30 08:58:23 2026`, `rocky.conf` `c101adf1…`); `vm list`
   showed only `rocky` running. `stage` passed (18 files). The first
   guarded stage, `source-copy-cached`, was **refused by the guard before
   it started anything**: `current physical free-page reserve
   below3GiB+512MiB`. f3 had 386,693 free pages (1.47 GiB) and 666,633
   inactive (2.54 GiB); the guard counts only free pages and needs
   3.5 GiB. At the second r21 build it saw 1,557,584 (5.9 GiB). Nothing
   was retried, and nothing was done to free memory (that would change
   f3). The root stays on f3 as evidence (staged inputs and the guard's
   `checks/`). **A decision is needed**: wait until f3 has 3.5 GiB free
   pages, or a change to the guard or the host, which is not this task's.
   Without the exporter there is no candidate package, so no kernel plan,
   bundle, argv record, bootstrap plan, staging trees or pins.

   **The one retry (r2, 15:19Z, after Rocky's maintenance reboot) was
   refused too.** Paul decided on one retry, with a new root
   (`/var/tmp/hfs-xz3-20261205-r29-r2`; r1 is kept). `vm list` showed only
   `rocky` (PID 21505, start `Sat Dec  5 15:18:59 2026`, `rocky.conf`
   `c101adf1…`, unchanged after). Free pages before were 1,158,949
   (4.42 GiB). The guard admitted `source-copy-cached` this time, but
   copying the 366 MB source archive into the root used up free pages fast.
   The guard's samples were 4.41, 4.41, 4.15, 3.91 and 3.52 GiB at 0.02 to
   1.0 s, and it stopped the stage at 1.7 s (exit -15, `current physical
   free-page reserve below3GiB+512MiB`). Afterwards f3 had 829,781 free
   pages (3.17 GiB), 36,179 inactive, and ZFS ARC at 9.76 GB. The ARC
   grows into free pages as files are written, so even right after a reboot
   this guard cannot get through a build's I/O on this host. Neither
   attempt was retried, and nothing was done to free memory. A decision is
   needed, for example on the guard's free-page rule (counting reclaimable
   ARC) or on an ARC limit on f3. Neither is this task's to change.
2. **Rocky has a kernel split (facts 20261205T144650Z).** Rocky runs
   `5.14.0-741.28.1.el9_9` (booted 2026-11-30), but the grub default and
   `saved_entry` are now `5.14.0-741.29.1.el9_9`: dnf #74 (2026-12-04)
   installed it, `needs-restarting -r` says a reboot is needed, and the
   nightly job defers the reboot ("requires explicit maintenance
   approval"). The newest transaction is #75 (2026-12-05 00:55 EET, one
   package). The sheet's run-day order treats a kernel split as a
   difference that needs a decision before Phase 1 (Checklist B compares
   `default_kernel` with `STOCK`), and a Rocky reboot is class A. **Resolved
   at 15:18:58Z:** with Paul's approval the coordinator ran one maintenance
   reboot (records in the private `reboot-20261205/`). Rocky now runs
   `741.29.1` (PID 21505), which is also the default and `saved_entry`.
   `STOCK` becomes `741.29.1` with the next facts, which wait until the
   exporter is decided.
3. **The window recipe's toolchain record.**
   `build-fdescfs-window-artifacts.sh` hashes
   `sysroot-capture/sysroot.tar.gz` (`eff7cf7b…`) into `toolchain.sha256`
   and exits 1 because that tarball is gone. It is not a build input, and
   it cannot be made again byte for byte. Every artifact was built, twice,
   before that line (below). The window build record either drops that
   line or names `capture.json` `c16fdc1c…` instead; that needs a small
   recipe change and its review.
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
- **1u4** (`a6f9af8`): `evretry` trusts only a recorded complete check;
  `archive-check.py` internal errors exit 2 (see below).
- **lq4**: all 58 sheet edits of
  [Run-sheet passes](../../Run-sheet-passes.md) applied, each to exactly one
  line (the generator stops otherwise), and the pass session functions
  added to the private `session.sh`.
- **The module path moved** to `git.buetow.org/homelabfs` (`daemon_cgo.py`
  checks it); this changes the daemon's build info.
- **Run ID `zq3-r29`**, guard root `/var/tmp/hfs-20261205-zq3r29-fdq`,
  private fill `/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-fill`.

## 1u4 and Phase 11 step 1a (coordinator, 2026-12-05)

1u4 is **merged** (`a6f9af8`) and this draft is rebased on it. The
session's `evtar`/`evcheck`/`evretry` are its text: `evretry` prints
`no-retry-needed` only when `NAME.check.json` records `complete: true`,
and otherwise STOPs (rc 2) without a retry; `archive-check.py` exits 2 on
an internal error. The sheet says, as the doc does, that any other
`evcheck` result is a STOP that leaves the copy unchecked (rc 2, or the
`ck` timeout's 124, or 137 after the kill), and that the unchecked copy
can be `NAME-2`. The remaining gap is closed here: step 1a's fence no
longer reads `$(ls $E/f3-evidence.tar $E/f3-evidence-2.tar …)`.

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
- Rerun on the `a6f9af8` session and snapshot: 11 of 11 pass.

## Phase 3 pod digest: zq3-r28's rule kept (hard stop declined)

The coordinator relayed the decision (2026-12-05): **keep zq3-r28's
behaviour.** Phase 3 block 1 prints `PM`; a digest other than the predicted
`34a71569…` is not a failure, but the operator explains it before `build`,
which needs only lq4's `p3-hash` pass. A gate on the digest (a `pgrant
p3-pod-digest` line that `build` would need) was considered and declined;
the sheet has no such line. It stays an operator check, as
[Run-sheet passes](../../Run-sheet-passes.md#lines-left-as-operator-checks)
lists it.

## Checks so far

- **FreeBSD cross sysroot, re-read from f3 (read-only, 2026-12-05
  14:45Z):** f3 still runs `15.1-RELEASE-p2` (`releng/15.1-n283596-aadd58dddcbc`).
  One `tar -c -L` of the r24 capture's 3,109 source paths, over pinned-key
  SSH; every file was written at its capture name under the r24 path
  (`/home/paul/tmp/codex/hfs-r24-20261105-0h1d6esn/sysroot-capture/root`),
  and **all 3,109 matched the r24 record in size and sha256**. So the r24
  `capture.json` was installed byte for byte: **capture hash still
  `c16fdc1c…`**. The wrapper `freebsd-cc` was restored from the r28
  package's build recipes (`ed9b79dd…`, as recorded). clang
  (`b6f5b486…`), `ld.lld` (`c4bde8f0…`) and go (`770b0d2e…`, go1.27.4)
  are unchanged since r28.
- **Daemon (CGO, r28 method, from `a6f9af8`):** two forced builds equal,
  `hfs-controlled-runtime` **`1ff46ea3…`** (r28: `6d8719af…`; the module
  path moved). A first pair from `66841e5` gave the same bytes.
- **fdescfs window artifacts (from `a6f9af8`):** two runs equal:
  `controlledruntime.test` `7489e8f2…`, `fdescfs-namespace` `6be45a09…`,
  the cross-checked daemon `1ff46ea3…`; the helper stripped is
  `7872b1b4…`, the same as r28's. The recipe then exits 1 at its
  toolchain line (Blocked, 3).
- **Guest kernel (6.1.190-hfs-xz3; two builds at the same O path):**
  `compare_kernel.py`: "actual clean full kernel, bzImage, all
  modules/config/symvers and ABI byte-identical; unbooted" (rc 0;
  `build.json` `0fd50ce1…` both); `abi.py collect` rc 0 on both;
  `check_abi_mismatch.py`: release, CRC and config mismatch controls
  refused (rc 0).

  | File | sha256 | vs r28 (`86bc0cb7` package) |
  |---|---|---|
  | `bzImage` | `c3148d83dff76e812a6fdf829db596c2f2102f4b698083829896e1614d68ade5` | differs |
  | `vmlinux` | `4ffe2453da922cc35cc8320ae775df2fdcb8837c5e6cdabdeb7e72b3cd556ed1` | differs |
  | `System.map` | `4a12b997e0960c2e2364ab353e27dc6bf5f6eadfb63d19d4f15e44c3317c46f1` | differs |
  | `config` | `692ed3fa048ec59704f554e3ddcea11b66e3f420e23489022b25387302fc1f6c` | same |
  | `Module.symvers` | `3e0cd91f9a6da9b1ea92f33c9e1f8ebcd33a1b9b92226784b6e18bcb9f39e828` | differs: new `hfs_*` exports (et4/at4) |
  | `abi.json` | `5613ac1e7afe4b2438670a9ec79a3d915025816387889824efcd143b3164dbfd` | |
  | all `.ko` modules | | all the same |

  GNU build ID `162a8334cedb7948c506f156f4517ba53569a299` (r28:
  `1817bbb3…`).
- **Read-only Phase 0/1 facts (`20261205T144650Z`, `take-facts.sh`):**
  `vm list` right before showed only `rocky` running (PID 53863, since
  `Mon Nov 30 08:58:23 2026` UTC, 12G; `backuprestoretest` Stopped).
  f3 15.1-RELEASE-p2, up 22 days; `fdescfs` and `fusefs` loaded, no fuse
  or fdesc mount; staging roots for zq3-r29 absent; f3 `/usr/bin/ssh`
  `6a9e5573…`. Rocky: kernel split (Blocked, 2), dnf #75, podman
  5.8.5-5, crun 1.29.1, conmon 2.2.1, systemd `running`, one boot since
  2026-11-30. These values are not yet written into the sheet.
- **lq4/br4/1u4 tests on `a6f9af8`** (no network, 2G scope):
  `test_sheet_pass*.py` 63 OK, `test_evidence_archive.py` 15 OK.
- **Generator:** all 58 lq4 entries and the br4 entries matched exactly one
  line; the 9r4 lines replaced zq3-r28's T6 and T8 lines; every hand edit
  matched once.
- **zq3-r28's text tests, ported to this draft** (private
  `scratch/text3-tests.py` and `text4-tests.py`; no network, 2G scope; the
  draft `session.sh`, zq3-r28's `sh/` helpers and the real
  `sheet-pass.py`; the committed zq3-r28 sheet as the "old" sheet):
  - round 3: **13 OK, 2 skipped**. The skipped two check the run-day
    section of the README and header, which only a finished fill has. The
    order, line and diff tests now accept lq4's `pneed`/`p5ok` prefixes and
    its `pgrant`/`p5pass` lines; every other Phase 5 line is still
    zq3-r28's. zq3-r28's last test ("a failed check does not block a
    separate line") is **reversed**: with no pass in the attempt, `select`,
    `stop-rocky` and T9's CALL make no host call, while the same lines
    without their prefix do.
  - round 4: **12 OK**; mutation check **32 of 33 killed**. The survivor,
    `>` to `>>` in the read, is equivalent: the line's own `test ! -e` runs
    first, so the file never exists at the redirect. The last test is
    reversed too: a `STOP` read leaves `p4-unsupported-test` ungranted, and
    the `process-observer` guard's `pneed` refuses (rc 1); a pass grants
    both (rc 0).
  - Three sentences from zq3-r28 that said "nothing blocks a separate
    later line" (Phase 4 read, Phase 5 `tee` rule, T9 ARM) now describe
    the lq4 passes that do block it.
