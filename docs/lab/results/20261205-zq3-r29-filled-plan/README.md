# zq3-r29 filled run inputs (2026-12-05)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r28 fill](../20261129-zq3-r28-filled-plan/README.md) ·
[zq3-r28 record](../20261130-zq3-r28/README.md) ·
[r29 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261205-r29/README.md)

These are the run inputs for `zq3-r29`, the twenty-ninth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the pin commit `f015868` (on `main` `3564a52`); the tools
snapshot is `f4d9208` (au4 and review round 1's `sheet-pass.py` fix on
top). **The candidate's baseline is
`3564a52`**. The fill branch also merges `main` `bcee7f2` (ar4: one doc
and one viewcontrol test), but nothing later.
`main` `7aa4538` (rt4) changes host Go (`guestbridge`,
`controlledvalidation`), so the daemon built from it would differ. It is
not in this fill, and it does not block r29: the run uses 42 of 128
credential rows. They follow
the [zq3-r28 fill](../20261129-zq3-r28-filled-plan/README.md) and its
[record](../20261130-zq3-r28/README.md).

**Run-day update R29-1 (run-day step 4, 2026-12-06; a reviewed update,
not yet reviewed).** On 2026-12-06 the r29 operator stopped at run-day
step 3, at 07:45Z, with no host change
([record](../20261206-zq3-r29/README.md), finding R29-1). f3's package
update of 2026-12-02 22:17Z (`python312-3.12.16_1`,
`gettext-runtime-1.0_2` and others) had changed two libraries in
Phase 4's step 0 list:

| File | zq3-r28 and the sheet | Now (07:43Z reading) |
|---|---|---|
| `/usr/local/lib/libpython3.12.so.1.0` | `6fc7b9b073e45288924c7b65c56a5727fbf4568d9ac3547462d68b877bc46bb4` | `6f9804558285460218c7977296833bf2de6bf741639855492513aae034d16d11` |
| `/usr/local/lib/libintl.so.8.4.6` | `d6d41808860173ae6d227935cd7bcfe130927a8a0c5746577f53164a20274339` | `3217a619ed232d5fcfe1d40e270d90a6e2f3ccbf5fb0ac3b2459bed83d3c89dc` |

- **Nothing else differs.** Every other step 0 hash equals zq3-r28's:
  `python3.12` `a66eb370…`, the kernel, both modules, the base libraries
  and the rest. `/usr/bin/ssh` is still `6a9e5573…`. The run-day launch
  facts' five files and the module list equal the fill's facts. The
  fill itself pinned none of these hashes; the sheet named the old
  libpython hash only in Phase 4's expectation text.
- **A record change only; no rebuild.** No pinned built artifact links
  either library. By `readelf -d` on the local copies:
  - the exporter `bhyve` `4be8a0b9…` needs only FreeBSD base libraries
    (libutil, libmd, libnv, libuvmem, libz, libsbuf, libcam, libcasper,
    libcap_pwd, libcap_grp, libnetgraph, libcrypto, libthr, libc);
  - its slirp helper needs libnv and libc;
  - the daemon `1ff46ea3…` and `controlledruntime.test` need libthr and
    libc;
  - `fdescfs-namespace` needs libc only.

  None of them contains a libpython or libintl string. `python3.12` only
  interprets the guards, `host.py`, `host_snapshot.py` and
  `fdescfs-window.py`. No guard pins a library hash, and the window plan
  takes Phase 4's live hashes. The exporter's clean double build on
  2026-12-05 (bytes equal) already ran under these libraries.
- **What changed in the fill:**
  - Phase 4's text names the new full hashes.
  - Phase 4 step 0 gains one local, read-only pass line. It is
    `pgrant p4-libs same` of the sheet helper's own `p4-python-libs.sha256`
    against `facts/f3-p4-python-libs-20261206T074340Z.sha256`
    (`4a3141d6…`), which is the operator's reading verbatim.
  - Block 2's plan upload, the first Phase 4 host change, now runs only
    behind `pneed p4-f1 p4-rocky-pin p4-libs`. Block 3's first guard runs
    behind `pneed p4-f1 p4-rocky-pin p4-libs p4-plan`. So any later library
    change stops the run there (fill2 review round 1; until then the line
    only printed).
  - Phase 0's `sha256sum -c` list also checks the facts file.
  - The header lists R29-1, and `pins.json` has a `run_day_update_r29_1`
    section.
  - `session.sh` (`d085be67…`), the `sh/` helpers, hpin, the staging
    tarballs and the tools snapshot are unchanged (fill2; fill3 below
    changes `session.sh` and two helpers).
- **Recommendation (not adopted here):** the fill's facts batch should
  hash Phase 4's whole step 0 file list, including the `python3.12`
  library closure, at fill time. Run-day step 3 would then compare like
  with like, instead of against the previous run's record.

**Run-day fix R29-2 (fill3, run-day step 4, 2026-12-06; a reviewed
update, not yet reviewed).** Attempt 2, under Paul's new GO, stopped in Phase 0b at
08:09:25Z ([record](../20261206-zq3-r29/README.md), finding R29-2).
- **What broke:** f3's login shell is tcsh. The cycle line sent
  `doas -n swapoff -a 2>&1 && doas -n swapon -a 2>&1`, and tcsh read
  each `2>&1` as the argument `2` plus `>& 1`, a redirect to a file named
  `1`.
  - swapoff removed `/dev/ada0p3`, then failed on `2` (rc 1), and swapon
    never ran.
  - The coordinator restored swap at 08:10:55Z, with Paul's approval.
    Rocky was untouched.
  - The `2>&1` came from fill review round 1's "keep stderr" item. The
    stub-f3 tests ran bash, so nothing caught it.
- **The fix:** the cycle line is now
  `rcsave p0b-swap f3 doas -n sh -s < $D/sh/p0b-cycle.sh`. tcsh parses
  only `doas -n sh -s`; `sh` reads the new hpin-pinned script
  `sh/p0b-cycle.sh` (`eaa03984…`) on stdin. Its semantics:
  - `swapoff -a`, then **always** `swapon -a`, also after a failed or
    partial swapoff, because swap must never be left off;
  - stderr goes to stdout, so `rcsave` keeps both in `p0b-swap.txt`;
  - the last line is `p0b-cycle: swapoff=N swapon=M`, and the exit status
    is 0 only if both are 0;
  - `p0b-swap.py done` (`8dd1de3e…`), and so Phase 1a's `p1ok`, now also
    needs that last line to read `swapoff=0 swapon=0`. Any failure still
    refuses Phase 1a.
- **A lint, so this cannot come back:** `scratch/f3-csh-lint.py`
  (private). It rebuilds the string tcsh receives for every `f3`, `tf3`
  and `f3m` call in the sheet and `session.sh`, skips `sh -c '…'` bodies,
  and flags a digit before `>`, `$(…)`, `<<`, sh control flow and
  `VAR=value` prefixes, with the line number.
  - On main's sheet (`08313a1`) it flags exactly line 1983, the old
    cycle line.
  - On the fixed sheet and `session.sh` it is clean.
  - Coverage: every code line that names an f3-family command is parsed
    (101 calls in the sheet).
  - Nothing else was flagged. Lines that have csh-special characters
    (`test ! -e`, a `!` followed by a space; `"[b]hyve"`, which csh does
    not glob inside quotes) have run under tcsh since zq3-r2, so they
    stay as they are.
- **Tested under the laptop's real tcsh** (`/usr/bin/tcsh`, no install
  needed). The sheet's cycle line ran through bash, the session's
  `rcsave` and a stub `f3` that hands the words to `tcsh -c`, as sshd
  does, with stub `doas`, `swapoff` and `swapon` on `PATH`.
  - The old line reproduces R29-2 (red): swapoff got `-a 2`, a file `1`
    appeared, and swapon never ran.
  - The new line, on success: both commands ran, stderr was kept, rc 0.
  - On a swapoff failure, a partial swapoff and a swapon failure: swapon
    ran every time, and rc was 1 with the matching last line.
  - `done` refuses every failure.
- **A new attempt needs a fresh evidence directory (a new rule, flagged
  for review).** The sheet had no mechanism: `E=$D/evidence` was fixed,
  and attempt 2's `$E` holds Phase 0b's run-wide once marker and its
  `rcsave` names.
  - This fill's `session.sh` (`efbe3ccb…`) sets `E=$D/evidence-fill3`.
  - Attempt 2's `$D/evidence` stays as evidence: never deleted, moved or
    reused.
  - The run ID stays `zq3-r29`, and no host path changes: attempt 2
    created nothing on f3 or Rocky beyond the swap cycle.
  - A later fill revision that must repeat Phase 0b takes a new directory
    the same way.
  - **The rule is limited (fill3 review round 1):** a fresh directory is
    allowed only while the old one holds no once marker other than
    `once-swap-cycle` and no state past Phase 0b. Attempt 2's
    `$D/evidence` meets this (no Phase 1 pass, nothing staged). The rule
    never bypasses another once-guard.

**Fill3 review round 1 (Phase 0b skip, the reviewer's option (i); not yet
reviewed).** Paul's Phase 0b rule was "one cycle; if it fails, STOP, no
retry", and attempt 2 already ran one. Since 08:10:55Z f3 has shown 0 KiB
of swap used with `/dev/ada0p3` present, so the cycle's purpose is met.
- **The skip:** `p0b-swap.py pre` (`8dd1de3e…`) now also reports
  `swap_devices` and two exclusive decisions: `"skip": true` (pass, at
  least one device, 0 KiB used) or `"cycle": true` (pass, swap in use). A
  failed pre-check is neither. At 0 used the sheet records
  `pgrant p0b-skip fields $E/p0b-pre.json pass=true skip=true
  swap_used_kib=0` and does not cycle: the cycle line runs only behind
  `"cycle": true`.
- **If swap is in use, the cycle runs exactly once, as before**, now with
  `hpin &&` first on its line.
- **`p0b-swap.py done` accepts either path.**
  - The clean cycle, as before; the reading must also say `"cycle": true`.
  - Or the skip: no once marker; `pass-p0b-pre` and `pass-p0b-skip` from
    the same lq4 attempt (the `pneed` attempt rule), both on the current
    `p0b-pre.json` by its sha256, the skip granted after the pre pass with
    `pass=true skip=true swap_used_kib=0`; and the reading itself shows at
    least one device and 0 KiB used.
  - A skip from an earlier attempt (the pre-check was granted again
    since), a rewritten reading, swap in use or no device all refuse.
  - Phase 1's fresh `p1-vms` check still needs a device and 0 used.
- **The STOP text:** after a failed cycle the operator takes and reads
  `p0b-post.txt` (is a device present, is every row at 0 used?) before
  asking Paul for a swapon. If swapoff failed with EBUSY, the device stayed
  in, and that swapon also fails, harmlessly.
- **Red-first tests** (private `scratch/p0b-swap-tests.py`; the sheet's
  lines run through bash, `sheet-pass.py` and a stub `f3` that hands the
  cycle to the laptop's real tcsh):
  - a skip at 0 used lets Phase 1a run, with no swapoff or swapon;
  - a skip with swap in use is refused by the sheet line, and a forged
    skip pass on such a reading is refused by `done`;
  - a reading with no device yields no pre pass and no skip, and a forged
    one is refused;
  - a skip from an earlier attempt, or on a rewritten reading, is refused;
  - with swap in use the skip is refused, the cycle runs once and is
    required: without it Phase 1a is refused; a once marker voids a skip.
- **Lint gaps closed:** `f3-csh-lint.py` also flags unquoted glob
  characters (csh aborts on "No match"), `>|`, `{ }` grouping and
  `export`. It now lints the values of the session's `NG` and the sheet's
  `W`, which are fixed assignments. **`ARM` and `RST` are excluded:** they
  are `sh/p10-argv.py`'s output at run time, whose tokens are only
  `[A-Za-z0-9_./:=-]`. Neither has run under tcsh in any run. A new
  stubbed smoke test runs the sheet's `ARM=`/`RST=` lines and their
  `f3 "doas -n $ARM"`/`$RST` lines through the real tcsh, with a stub
  `doas` that prints its argv: both arrive word for word. Sheet and
  session stay clean.

**Run-day update R29-3 (fill4, run-day step 4; a reviewed update, not yet
reviewed).** Attempt 3, under Paul's own GO of 18:12Z, stopped at run-day
step 3 at about 18:15Z with no host change
([record](../20261206-zq3-r29/README.md), finding R29-3): Rocky's
`/root/.ssh/authorized_keys` had changed outside the run.
- **The change:** at 09:00:15Z Paul added his ED25519 `paul@zen` key
  (`SHA256:evvSnhS/e5lA7daVrkK0fD1QbnBR3GwrLKiena0iwVc`). The file is now
  657 bytes with two keys, RSA 3072 `paul@computer` (the old pinned key)
  and `paul@zen`, sha256 `48ca9084…`. Before it was 567 bytes, one key,
  `e08542dc…`. **This is Paul's deliberate change (confirmed 2026-12-06
  about 18:18Z), and the `zen` key stays.** Rocky's backups
  `authorized_keys.bak-zen-20261206` (567 B) and
  `authorized_keys.bak-zen2-20261206` (1,129 B, 08:54Z) are Paul's; the
  run never reads or touches them.
- **Re-pinned to `48ca9084…`:** Phase 1's expected `p1-rocky` reading,
  Phase 4 step 5's `observer_key.py enrol --expect-sha256`, Phase 5x step
  6, Phase 12's check, the abort rule's "Phase 12 check on every path",
  and `pins.json` (`observer.authorized_keys_sha256_pre_run` and a new
  `run_day_update_r29_3` section). The fill-day facts keep `e08542dc…`:
  they are a reading of 2026-12-05 and are not rewritten. The new facts
  file `facts/rocky-akeys-20261206T181419Z.txt` (`5f35cbd8…`) is a verbatim
  excerpt of the operator's two saved readings: the `ls -lZ`, hash and
  count lines, and the public key fingerprints.
- **Enrolment and restore keep the `zen` key.** No sheet line, session
  function or helper writes a copy, backup or pinned version of the key
  file; only `observer_key.py` (tools snapshot, unchanged) changes it.
  `enrol` appends its one observer line to the **live** file, and only if
  that file has the pinned hash. `remove` (Phase 5x, Phase 11 and the
  Phase 5 abort, with `--expect-sha256 $EA`) deletes exactly that line,
  and `restored_pre_run: true` proves the result is the pre-run bytes:
  the live two-key file, `48ca9084…`. So there is no fill copy to
  replace.
- **Tests** (private `scratch/r29-3-tests.py`, written red first): the
  sheet's real enrolment, `EA` and both removal lines run through bash
  against a stub Rocky home with a two-key file, with the snapshot's
  `observer_key.py` patched only in its fixed paths and in the interpreter
  and staged-file pins.
  - With the fill4 lines, the `zen` line survives enrolment and both
    removals, and the result is byte for byte the pre-run two-key file.
  - **Red:** the fill3 lines (`e08542dc…`) on the two-key file refuse at
    enrolment and write nothing. So the old lines would not have dropped
    the `zen` key. They would have stopped the run at Phase 4 step 5,
    after Phase 1a to 4's host changes, if run-day step 3 and Phase 1 had
    not stopped it first.
  - The fill4 lines refuse the old one-key file too.
  - No sheet line, session function or helper writes the key file.
  - **Gap:** the real `paul@zen` line is not in any saved reading (only
    its fingerprint), so the stub file is synthetic with the same shape
    and size, and the stub maps the pin `48ca9084…` to the stub file's
    hash. The tests prove the mechanism, not the real bytes; on Rocky,
    `enrol` itself refuses anything but `48ca9084…`.
- **Nothing else in the step-3 facts differs** from the fill's facts,
  apart from time-varying values: f3 swap at 0 used (expected since
  08:10:55Z), memory counters, dates and uptime, the run day's daily
  stamp with dnf newest still #75, journal lines, `audit.log` size,
  and the f3 `daemon` PIDs (the same daemons). The Phase 4 step 0 hashes
  equal the R29-1 facts file.
- **Evidence directory:** attempt 3's `$D/evidence-fill3` holds only its
  `RUN-LOG.md` and `RUN-TRANSCRIPT.txt`: no pass, once marker or `rcsave`
  name. So the next attempt uses it as it is (`session.sh` unchanged),
  and keeps attempt 3's two files.

**Authority (as of fill4).** Paul gave GO twice on the first run day: about
07:3xZ for attempt 1 (stopped at run-day step 3, R29-1) and about 08:08Z
for attempt 2 on fill2 (stopped in Phase 0b, R29-2). Both GOs covered the
sheet as it stood then. After the first GO, the operator key was copied
into the private `operator/` directory under Paul's standing approval
(the coordinator's account); it is used only through `sign_watch.py`,
and this fill never opened `operator/` or read a key. Attempt 3 ran under
Paul's own GO of 18:12Z on fill3 and stopped at run-day step 3 (R29-3).
**Paul has given the GO in advance for the next attempt, once fill4 passes
review** (the coordinator's account). Until that review passes, no GO
covers fill4. Every class A step in the [run sheet](run-sheet.md) needs
that GO, the Phase 1a unload and T7 (A8) included. It covers the GO
conditions below, in particular:
- **Phase 0b: skip if swap is at 0 used; otherwise one cycle in attempt
  3, the second in run zq3-r29 after R29-2;**
- **the new evidence-directory rule** (`E=$D/evidence-fill3`, limited as
  above);
- **R29-3's re-pin:** Rocky's `authorized_keys` is expected at the two-key
  `48ca9084…`, with Paul's `paul@zen` key kept through enrolment and
  restore.

**zq3 acceptance stays incomplete by design**, because T5 does not run.

**Paul decided both fill blockers (2026-12-05, via the coordinator):**
- **au4: the native guard's 3.5 GiB sanity floor counts reclaimable ZFS
  ARC** (`e709b00`), with 4u4's rule from `native_guard.py`:
  - the counted value is free + inactive + max(0, `arcstats.size` −
    `c_min`), from one strictly parsed `sysctl -i -e` call;
  - missing ARC counts 0, and a partial ARC pair is refused;
  - **the hard 1 GiB free floor is unchanged and never counts ARC**: it
    protects Rocky.

  `native-test-guard.py` (`ab646cf9…`) and the fill's `memgate` helper
  `sh/mem-floor.py` (`dd664009…`) apply it. At the facts: free 636,123
  pages (1 GiB floor met) and free + inactive 673,358 pages. That was
  244,146 short alone, but **with 2,399,073 pages of reclaimable ARC it
  is 3,072,431, 2,154,927 pages above the 917,504 floor**.
- **Phase 0b: one swap cycle on f3** (fill3: skipped at 0 used, see
  above), class A, right before Phase 1
  inside the GO window: `sh/p0b-cycle.sh` through `doas -n sh -s` (swapoff
  -a, then always swapon -a; R29-2). f3 had
  19,272 KiB of swap in use at the facts, and Phase 1 stops on any. It
  runs in the lq4 pass style:
  - a pre-check pass (`p0b-pre`, `sh/p0b-swap.py` `8dd1de3e…`, run only
    behind `hpin`): Rocky `Running (21505)`, every other VM `Stopped`,
    `/dev/vmm` only `rocky`, and **free pages alone** covering the swap
    in use plus 1 GiB. The ARC never counts toward that floor (review
    round 1). At the facts: 2.61 GB against 1.09 GB;
  - the skip (fill3), only if that reading shows a device and 0 KiB
    used: the pass `p0b-skip`, and no cycle;
  - otherwise the cycle itself, only behind `hpin`, `pneed p0b-pre`, the
    reading's `"cycle": true` and a once-per-run marker, through `rcsave`
    (output with stderr, and rc kept);
  - a post-check: the saved rc is `0` (`p0b-swap-rc`), and `swapinfo -k`
    shows at least one device, every row with Used 0 (`p0b-post`).

  **If swapoff fails: STOP**, with no retry and nothing forced; swapon
  has already run once (R29-2). If swapon failed, Paul is asked to
  approve `f3 'doas -n swapon -a'`, so f3 is not left without swap. **The stop is
  executable** (review round 1): Phase 1a's `p1ok` runs `p0b-swap.py done`
  and needs Phase 1's own `p1-vms` pass. A failed swapoff, swapon or post
  check, or a Phase 0b that neither cycled nor recorded a valid skip, refuses Phase 1a and so everything after
  it. `sheet-pass.py` (`f4d9208`) also refuses a swap table without a
  device, in Phase 5's `vms` and Phase 6's `idle`. Phase 1's zero-swap rule
  is unchanged.

**GO conditions** (what Paul's GO for r29 covers, besides the earlier class
A steps; Paul's new GO for attempt 3 must cover all of them):
- Phase 0b: skip if swap is at 0 used; otherwise one cycle in attempt 3,
  the second in run zq3-r29 after R29-2;
- the new evidence-directory rule: `E=$D/evidence-fill3`, attempt 2's
  `$D/evidence` kept untouched, allowed only while an old directory holds
  no once marker other than `once-swap-cycle` and no state past Phase 0b;
- R29-3: Rocky's `authorized_keys` expected at `48ca9084…` (two keys,
  `paul@zen` kept) in Phases 1, 4, 5x and 12;
- the run under au4's guard rule;
- T7 (A8);
- the Phase 1a unload.

Stopping Rocky's tmpfiles-clean timer is not part of it (ar4, below).

**Run timing.** Every run follows the [run-day order](#run-day-refresh).
**Phase 5 starts by 21:25 UTC** on the run day, and the run ends before the
next 22:55 UTC dnf run (cutoffs: no new case or step after 22:15 UTC,
fallback 22:35 UTC, guest poweroff before 22:45 UTC). These fixed times
assume winter time.

## What changed since zq3-r28

- **Run ID** `zq3-r29`, guard root `/var/tmp/hfs-20261205-zq3r29-fdq`,
  private fill `/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-fill`.
- **Candidate `f4669d5f…`** (from `3564a52`, also its repository baseline).
  All three parts are new bytes, and none has run on f3 or Rocky:
  - guest kernel `6.1.190-hfs-xz3`, bzImage `c3148d83…`, build ID
    `162a8334…` (8r4, kt4/et4, at4: patches 0002, 0003 and 0005);
  - CGO daemon `1ff46ea3…` (jt4's lock-owner and close-sequence recycling,
    kt4's host checks, the module path move to `git.buetow.org/homelabfs`);
    Phase 4 step 1a must qualify it;
  - window artifacts `controlledruntime.test` `7489e8f2…` and
    `fdescfs-namespace` `6be45a09…`, rebuilt with the daemon;
  - **native exporter `4be8a0b9…`** (br4: an inner endpoint refusal is
    answered `UNAVAILABLE`), built on f3 in root r3 under 4u4's guard.
- **Repository pins (`f015868`):** `controller.py` (`ADMITTED` and
  `FD_ATTR` name `f4669d5f`, the refusal says "use the r29 rebuild"),
  `rocky_kernel.py`, `argv.py` (exporter pin `4be8a0b9`), the committed
  runtime spec (exporter pin only), the window `pins.json`,
  `build-record.json` and the recipe's default candidate, their tests and
  the run-plan rows. The r28 evidence README is marked superseded.
- **Procedure (on `main` since zq3-r28):** 8r4, 9r4 (T6 and T8 lines with
  `check-lock-report.py`), aq4, jt4, kt4/et4 (prepaid cleanup units, the
  charge-line findings and per-case claim counts), at4, br4 (Phase 11
  `evtar`/`evcheck`/`evretry`), 1u4 (`evretry` trusts only a recorded
  complete check) with the `evpick` fence line, and lq4's 58 pass edits
  ([Run-sheet passes](../../Run-sheet-passes.md)). zq3-r28's Phase 3 pod
  digest rule is kept: a digest other than the prediction is explained
  before `build`, with no gate on it.
- **au4 (`e709b00`, on this branch) and Phase 0b** (Paul's decisions of
  2026-12-05; details at the top). The sheet's memory texts (header,
  Phase 1 `memgate`, Phase 4) count reclaimable ARC. Phase 0b replaces
  the old "no swap clearing" section. The Phase 1, Phase 5 and Phase 6
  swap texts point at it. The f3 staging tarball (`d7788c7a…`) carries
  the new guard.
- **Review round 1 fixes** (blocked on three items; this commit):
  - **Phase 0b now gates Phase 1a.** `p1ok` runs `p0b-swap.py done "$E"`
    and needs Phase 1's new `p1-vms` pass on a fresh
    `vm list; swapinfo -k`. `sheet-pass.py` (`f4d9208`) refuses a swap
    table without a device row in `vms` and `idle`, so f3 left without
    swap stops Phases 1a, 5 and 6.
  - **The pre-check counts free pages only** against the swap used plus
    1 GiB; the ARC never counts toward that floor.
  - The pre-read also checks that `/dev/vmm` holds only `rocky`, and the
    helper runs behind `hpin &&`. The cycle keeps stderr (since R29-2,
    inside `sh/p0b-cycle.sh`; round 1's inline `2>&1` broke under tcsh).
    If swapon fails after swapoff, the STOP text names
    `f3 'doas -n swapon -a'` for Paul to approve.
  - Phase 0b is in the header's run-day order (step 7) and in the
    Phase 0 GO paragraph.
  - T7's run line now runs behind a fresh `budgetok T7`, the same lq4
    pattern as the request line before it.
  - Doc fixes: zroot 337G free; the tmpfiles timer is the coordinator's
    recommendation, and Paul decides with the GO.
  - The tools snapshot is `f4d9208`. Its only change against `e709b00` is
    `sheet-pass.py`, its test and the passes doc, none of them staged.
    So both staging tarballs are unchanged.
- **ar4 (`main` `bcee7f2`, merged into this branch; docs and one
  viewcontrol test only, the candidate is unchanged):** zq3-r28's R28-3
  and R28-4 recalls are expected host behaviour. The sheet takes
  [its rules](../../Run-sheet-passes.md#recalls-in-cases-and-releases-ar4):
  an `EXPECTED_TARGET` recall is R27-2 again after an `advance not
  adopted` line, expected with scope `ALL`, and a finding against xf4
  with scope `DOMAIN`; a `CALL_CONFLICT` recall is expected only with
  the other session's `attribute re-check failed` or 4h4 `view moved past
  the granted lease` line (1h4's BLOCKED re-check line does not count),
  otherwise a finding against vj4; `advances` 0 or null stays a finding
  against xf4. Phase 11 gains the evidence line
  `p11-guest-tmpfiles.txt` (Rocky's `systemd-tmpfiles-clean` journal).
  **Stopping Rocky's tmpfiles-clean timer in the test boot was not
  adopted**: it would change Rocky's runtime state. That is the
  coordinator's recommendation; Paul decides with the GO.
- **Facts:** Rocky now runs the stock `741.29.1` (PID 21505); dnf newest
  #75; python3.9 changed; f3 modules ids 45/46; swap in use; UEFI vars
  `43edae46…`.

## Phase 1 facts (2026-12-05 15:35:25Z)

Read-only, as in zq3-r28: pinned host keys, `StrictHostKeyChecking=yes`, no
global known_hosts, one bounded batch per file. Nothing was written on f3 or
Rocky. The [public facts](facts/) are zq3-r28's set (the dnf file is now
`rocky-dnflast-…`); the Rocky Phase 1 batch, the stderr files and the f3 ssh
line stay private. Earlier facts of 14:46:50Z (before Rocky's maintenance
reboot) are kept privately as a record; no input uses them.

**f3:**
- boot `1794574308`, unchanged; `rocky` Running (PID 21505); every other
  VM Stopped; `/dev/vmm` holds only `rocky` (iormesh released);
- `fdescfs.ko` 45 and `fusefs.ko` 46 loaded (left by zq3-r28), no
  fuse/fdesc mount: **Phase 1a runs**;
- **swap 19,272 of 2,097,152 KiB used** (Phase 0b cycles it);
- memory: free 636,123 pages, inactive 37,235, active 380,081, wired
  2,967,863; ARC 10,354,099,328 bytes (`c_min` 527,494,912). Free +
  inactive alone is 244,146 pages below the 917,504 floor; with the
  reclaimable ARC (au4) it is **2,154,927 pages above**; free is above the
  262,144 floor;
- the r29 staging, window and guard-root paths are absent; zroot ONLINE,
  337G free; f3 `/usr/bin/ssh` `6a9e5573…`, unchanged;
- **UEFI vars `43edae46…`** (`234b6c57…` at the zq3-r28 fill);
  `rocky.conf` `c101adf1…` unchanged.

**Rocky:**
- lstart `Sat Dec  5 15:18:59 2026` UTC, boot ID
  `285b372e-778a-49f4-837f-756a3ece3955` (the approved maintenance reboot
  of 2026-12-05, before the exporter's r2 build);
- **running kernel = grub default = `saved_entry` = `741.29.1`**,
  `next_entry` empty, `needs-restarting -r` `rc 0`, systemd `running`;
- Enforcing; no `/.autorelabel`, `hfs-xz3` boot file or `/etc/homelabfs`;
  `authorized_keys` `e08542dc…` (one line; R29-3: now `48ca9084…`, two
  lines); **python3.9 `592ccc3a…`**
  (zq3-r28: `729ac37f…`);
- stamp `2026-12-05` (00:55:07 EET). dnf **#75** (2026-12-05 00:55) altered
  one package (perl-HTTP-Date); **#74** (2026-12-04) installed `741.29.1`.
  The pod runtime hashes and NEVRAs equal zq3-r28's, so the pod pins did
  not move;
- the r1 to r28 leftovers (`/root/hfs-zq3-zq3-r{1..28}-*`,
  `/var/tmp/hfs-zq3-zq3-r{1..28}`) are still there, as evidence.

## Run-day refresh

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat f4d9208 <main>` over the tools: it
   must be empty, or show tests and docs only.
3. **Read-only facts, for comparison only,** against the 15:35:25Z ones.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **Paul's GO.** The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a
   new Phase 1** (`p1begin` first), **then Phase 1a straight away.** A
   difference found here stops the run; start again at step 1. Phase 0b
   runs once per run: a later Phase 1 keeps its outcome, `p1ok` checks it
   (`p0b-swap.py done`), and the `p1-vms` pass reads swap again.

What a difference means:
- **dnf #76 or later:** stop for a reviewed update, even if nothing pinned
  changed.
  In that case, update `n1-gate.py`'s expected transaction and the sheet's
  N1 lines, then its hpin in `session.sh`, then `session.sh`'s hash in the
  Phase 0 list and `pins.json`. hpin refuses a stale pin.
- **The running kernel differs from the grub default (the kernel split):**
  Paul must approve a reboot. Then come a new fill and its review.
- **A Rocky restart, an f3 reboot or changed UEFI vars:** a new fill and
  its review. Changed UEFI vars also need a new argv record.
- **A changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed.
- **Changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed.
- **iormesh VMs, swap or modules:** the sheet's stops apply unchanged, and
  Phase 1's memory floors (au4) must be met. Phase 0b's cycle runs once
  per run; if swap is in use again at Phase 1, the run stops there.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt. An old
pass stops counting only after `p1begin` starts a new attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run. Phase 2 does not start before then either (23:30 UTC). **The sheet's
fixed UTC cutoffs assume winter time (EET, UTC+2).** In summer time they
would be an hour too late: Phase 1's EET check stops the run, and the sheet
needs a reviewed update.

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Candidate manifest | `f4669d5ff6d4413b57f70c0dbb8dd78ecbb1b49f843f5dd07b914c50c4ceece5` |
| `hfs-runtime-prep` / signer | `77339eed…` / `74885bb3…` (go1.27.4 at `f015868`, `vcs.modified=false`; two builds of each were identical) |
| `controller.py` / `rocky_kernel.py` / `correlate.py` | `00402dce…` / `451e908d…` / `8e685ac8…` |
| `guest.py` (the batch `probe_sha256`) | `e436ae72…`, unchanged |
| `argv.py` (exporter pin) | `361999e4…` |
| Spec | `abd87215…` (zq3-r28's, renamed, with the new exporter pin) |
| Bundle: runtime config / request template / volume-init | `7b904ca4…` / `c6fa4b51…` / `5fb60a4a…`; sessions hfs0 `7db9264b-…`, hfs1 `1286d616-…`; volume `d2539fd9-…` |
| Argv record | `0600ba9c…`, args `a033ff9f…` (UEFI vars `43edae46…`) |
| Kernel plan | `81c35844…` (stock default `741.29.1`) |
| Bootstrap template / filled plan | `11fa0ef0…` / `26436f2e…` |
| Batch template / synthetic check copy (not a pin) | `847df5d0…` / `17430429…` |
| Guard argv | `05329194…` |
| Pod template | `636b7196…` (runtime pins equal zq3-r28's) |
| Lock-probe templates m0 / m1-T8 | `0dde5150…` / `7e145157…` (`guest-lock-probe.py` `5c594ab9…`) |
| Window pins | `d484a131…` |
| Tools snapshot `$S` | `git archive f4d9208` (au4 and round 1's swap device rule; `repo_commit` in pins) |
| `sheet-pass.py` (round 1) | `506c67d0…` |
| `native-test-guard.py` (au4) | `ab646cf9…` (zq3-r28: `576d802a…`) |
| Staging tarballs f3 / Rocky | `d7788c7a…` / `13b5b153…` |
| `session.sh` / watcher | `efbe3ccb…` / `abab04ca…` |
| `p0b-swap.py` (Phase 0b checks, new) | `8dd1de3e…` |
| `p0b-cycle.sh` (Phase 0b cycle, R29-2) | `eaa03984…` |
| Rocky `authorized_keys` (R29-3) / its facts excerpt | `48ca9084…` (was `e08542dc…`) / `5f35cbd8…` |
| `n1-gate.py` / `p4-observer.py` / `p10-baseline.py` | `18534871…` / `64f71832…` / `7eb951d3…` |
| `p10-retained.py` / `p10-seq.py` / `mem-floor.py` (au4) / `guard-budget.py` / `gate-pass.py` | `ae19f8ec…` / `15b4afc2…` / `dd664009…` / `d9dedd81…` / `46abc136…` |

The staging tarballs hold the same file set as zq3-r28's, renamed to
zq3-r29 (35 extracted hashes matched). Against zq3-r28, these changed:
- **f3:** the daemon, the two window artifacts, **the exporter**,
  `argv.py`, **au4's `native-test-guard.py`**, the argv record,
  volume-init and the runtime config;
- **Rocky:** bzImage, System.map, the kernel plan, `rocky_kernel.py` and
  9r4's `guest-lock-probe.py`.

The private keys, the runtime config and the tarballs are never committed.

## Signing and run-time fills

As in the [zq3-r28 fill](../20261129-zq3-r28-filled-plan/README.md#signing-and-run-time-fills),
with these values:
- the watcher `abab04ca…` signs only the two exact commands in `pins.json`
  (`bootstrap.signer_enroll` and `signer_bind`), and only with the signer
  `74885bb3…`;
- the operator key path is
  `/home/paul/tmp/claude/hfs-xz3-20261205-r29/zq3-r29-fill/operator/operator-signing-key`.
  Since Paul's first r29 GO it holds the key, copied under his standing
  approval and used only through `sign_watch.py`.

The run-time fills are zq3-r28's, with stock `741.29.1`, dnf #75, module
ids 45 and 46, the 15:18:59Z incarnation, and daemon `1ff46ea3…` in F3a
(**required**). F1 (`6a9e5573…`) and F24 (`hfs_fdattr`) are filled. **`PM`
is not predicted** this time (below).

## Checks

All ran on the workstation, with no host contact.

- **Plans and negatives:** `argv.py verify` and `check-argv` pass on the
  record. The kernel plan passes; the r28 package (`86bc0cb7`) refuses
  (rc 2). The bootstrap template refuses and the filled plan passes;
  the r28 manifest and kernel plan, a missing fd_attr field and the r28
  (`6d8719af`) and older daemons refuse. The batch template refuses as
  designed and the synthetic copy passes; `86bc0cb7` (r28), `63b9060b`
  (r27) and older candidates refuse with "use the r29 rebuild". Guard
  argv equals `bootstrap.py`'s; the pod template passes and its
  malformed variants and old fixture pins refuse.
- **Window (synthetic fills):** zq3-r8's real facts with the r29 hashes
  fill; the r28 to r20 artifact hashes and facts with both modules loaded
  refuse.
- **Staging:** `build-stage.sh` built both tarballs; each extracted hash
  matched its pin.
- **N1 gate:** 24 fixed-time checks, all as expected. The real #75 facts
  give `dnf_unchanged` true; a #70 record (zq3-r28's expectation), the #74
  kernel record and a synthetic #76 give false (`phase1` rc 3, `gate`
  STOP); zq3-r28's own gate reports false on the #75 facts.
- **Helpers on zq3-r28's real records:** the process observer (renamed
  with `1ff46ea3…` passes; with its own `6d8719af…` or unrenamed it
  refuses), the fence on the cut-short Phase 11 evidence and on T6's owner
  snapshot (`fenced: false`), recalls (4; advances 33), READY and batch
  fill (refuse the r28 run), admission (6418 ms, no failure),
  `p5-recheck` (zq3-r28's lstart refuses, 15:18:59 passes),
  `p5-estimate` (byte for byte), the lock-probe templates and the `NG`
  line. Guard budget: 22 cases on zq3-r28's journal, all as expected. The
  watcher signed only the two exact requests with a fake signer, and the
  real pin refused the fake one.
- **`evpick`** (`scratch/evpick-tests.py`, private, 11 cases, real
  `sheet-pass.py`, the sheet's exact lines): 11 of 11 pass.
- **zq3-r28's text tests, ported** (`scratch/text3-tests.py`,
  `text4-tests.py`, private, no network, 2G scope; the finished sheet and
  this README, the r29 `session.sh`, zq3-r28's `sh/` helpers, the real
  `sheet-pass.py`): round 3 **15 OK** (the two run-day tests now run on
  this README; the run-date test is ported to the fill day 2026-12-05 and
  refuses any later date, and the rule list names `#76 or later`), round
  4 **12 OK**, also after the ar4 edits.
- **au4, red first** (task au4 annotated): the new `MemoryFloorTests` in
  `tools/lab/test_native_test_drive.py` (11 tests) gave 18 failures and
  3 errors on the old guard. They cover a pass with ARC, a refusal when
  short, `c_min` above `size`, missing ARC, malformed and partial
  readings, and the 1 GiB floor still refusing with a 64 GiB ARC. On
  `e709b00`: 55 OK with the guest_capture, guest_modes and single_node
  modules.
- **`mem-floor.py`** (`scratch/mem-floor-tests.py`, private, 9 tests):
  red first on the old helper gave 4 failures and 5 errors. Now 9 OK.
  They cover the same cases, plus `gate-pass.py`'s shared check and
  `memgate`'s one `sysctl -i -e` command.
- **Phase 0b** (`scratch/p0b-swap-tests.py`, private, 11 tests): the
  helper's pre and post checks (facts pass; another VM running, memory
  short, malformed tables, swap still used refuse). The sheet's own
  block lines also run in bash, with a stub `f3` and the real
  `sheet-pass.py`:
  - the good path grants all three passes, with one swapoff;
  - a second cycle is refused by the once marker;
  - a failed pre-check never cycles;
  - a failed swapoff grants nothing after it;
  - a pass from another attempt is refused.

  `hpin` pins the helper. Phase 0b comes before Phase 1, and the code
  holds exactly one `swapoff` and one `swapon`. 11 OK.
- **Review round 1, red first, no network, 2G scopes:**
  - `sheet-pass.py`: `test_swap_table_needs_a_device` failed on the old
    tool (rc 0 for a header-only `vms` table), and passes on `f4d9208`.
  - The pre-check: `test_arc_never_counts_toward_the_free_floor` (the
    reviewer's 256 MiB free, 2 GiB ARC, 100 MiB swap) and the reworked
    floor test failed on the old helper (2 failures).
  - Phase 1a: seven tests run the sheet's Phase 0b block, Phase 1's
    `p1-vms` lines and Phase 1a's two `p1ok && … kldunload` lines in
    bash, with a stub `f3` and the real `sheet-pass.py`. Against the old
    `session.sh` (`acf04124…`), 7 failed: Phase 1a ran after every
    failure. Now the unloads are refused after:
    - a failed swapoff;
    - a failed swapon (no device left);
    - a failed post check;
    - a post table without a device;
    - a skipped Phase 0b;
    - a Phase 1 table without a device.

    They still run after a complete Phase 0b.
  - `done` mode on its own: the rc, pre pass, post table and its order,
    and a link that is refused. `/dev/vmm` must hold only `rocky`.

  `p0b-swap-tests.py` **21 OK**, `mem-floor` 9, text3 15, text4 12,
  `evpick` 11, and the N1 gate and guard budget all as expected.
  `test_sheet_pass*`, `test_evidence_archive` and `test_native_test_drive`
  pass. The whole `tools/lab` suite ran in a loopback-only network
  namespace (`unshare -rn`, `lo` up), with no outside network: 476 tests,
  468 passed, 4 skipped, and 8 failed only because of the user namespace.
  - `test_runtime_volume_init` (6) and `test_smoke_probe` (1): `chown` to
    an unmapped uid fails with EINVAL.
  - `test_runtime_guard` (1): the guard refuses ancestors that are not
    owner-controlled, because uid 0 is mapped.

  The three modules pass outside the namespace (OK, 2 skipped). None of
  their files changed since `e709b00`, and the run before this round
  passed 475 of 475 (3 skipped) outside it. A first run with `lo` down
  hit its 3000 s timeout (rc 137; the scope's memory peak was 75.5 MB, so
  it was not the cap): the socket tests could not bind.
- **After au4 and Phase 0b** (2G scopes): `test_sheet_pass.py`,
  `test_sheet_pass_lines.py`, `test_evidence_archive.py` and
  `test_native_test_drive.py` **100 OK**; the whole `tools/lab` suite
  **475 OK** (3 skipped); the ported text tests 15 and 12 OK, `evpick` 11
  OK, the N1 gate and guard-budget checks as expected.
- **Repository suites at `f015868`** (after the pins, red first recorded):
  retained9p 461 OK, directlaunch 26 OK, artifacts 62 OK, `tools/lab`
  469 OK (3 skipped), `go test ./internal/runtimeprep` ok.
- **Again on the finished fill** (2G scopes, no network for the sheet
  tests): `test_sheet_pass.py`, `test_sheet_pass_lines.py` and
  `test_evidence_archive.py` **78 OK**; retained9p 461, directlaunch 26
  and artifacts 62 OK; `tools/lab` 468 of 469 (3 skipped). The one
  failure, `test_unread_worker_diagnostics_are_drained_past_garbage`
  (9r4's lock-probe report), ran at laptop load about 17 with a full Go
  suite beside it: the drain saw one worker's late diagnostic, not both.
  The test assumes both workers have sent theirs before cleanup stops
  them, so it is a timing race in the test. The module passed three
  reruns at once. It is a test finding, not a fill input.
- **Go** (the branch's Go equals `bcee7f2`'s: `3564a52` plus ar4's
  viewcontrol test):
  - `go test -p 1 ./...` (4G scope, laptop load 17 to 19): 29 packages
    `ok` and 11 without tests. `internal/controlledruntime` hit `go test`'s
    default 10-minute timeout. It passed alone with `-timeout 35m`
    (708 s), so that is the load against the default timeout, not a
    failure;
  - `go test -race -p 1 -timeout 60m`, run once, **without
    `internal/viewcontrol`**, which alone takes over 20 minutes under
    `-race` on `main` (task 0u4). It ran in a 6G scope under the harness
    lock: 28 packages `ok` and 11 without tests, no data race.
    `internal/controlledruntime` failed one subtest:
    `TestZQ3T1CredentialsReplay/advance_true,_prompt_cleanup` measured
    4m48s against T1's 4m0s budget (modelled 22.03 s plus 4m26s of this
    host's work under `-race`). Its recall and advance counts held (35
    advance grants, 10 self admissions, 2 RELEASE recalls, no
    CALL_CONFLICT). The test says its measured check "may fail on a much
    slower or -race host". The same package passed without `-race`;
  - `golangci-lint run ./...`: two staticcheck QF1001 suggestions
    (De Morgan) in `internal/guestbridge/dispatch.go:226` and
    `internal/journal/segment/cursor.go:147`. Both are on `main` already
    (last changed by the module path move `2b0d1e7`), and nothing here
    touches them.
- **Guest suites** ([candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261205-r29/README.md#gaps)):
  view, view `--pressure`, capture, requests, dirty, controlled,
  `build.py --module-objects` and controlled_provider passed.
  controlled_received `--scenario both`: the first run (rc 1, 685 s, load 17
  to 22) missed the 1 s WAIT window in WaitFirstYieldMissed and
  WaitReleaseOverrun, and then `run.py`'s own 8 GiB floor stopped it. **The
  one rerun in a quiet window passed** (rc 0, 4477 s, all 28 host stages,
  load 4.8 at its start), so the misses came from the load.
- **Not rerun:** zq3-r28's sheet dry run, recall scenarios and review
  round tests (the private `dryrun/` harness). The sheet's commands are
  zq3-r28's plus the lq4, 9r4, br4 and 1u4 lines; the text tests above
  check those lines, not a full dry run.

## Findings and open questions

- **Q1 f3 memory: decided (au4).** Without the ARC, f3 was 244,146 pages
  below the native guard's 917,504-page floor; with reclaimable ARC it is
  2,154,927 above. The ARC can shrink to `c_min` only if FreeBSD reclaims
  it under pressure. The run's guard samples memory at each stage start,
  and `memgate` reads it again in Phase 1 and right before Phase 4.
  Neither has been seen on f3 under this rule yet. The 1 GiB free floor
  is unchanged.
- **Q2 f3 swap: decided (Phase 0b).** One cycle, behind its pre-check
  pass; fill3 skips it when the reading shows 0 used (attempt 2's cycle,
  R29-2, then the restore left f3 at 0). It is class A, part of the GO. If swapoff fails, the run stops,
  and Paul decides again. As zq3-r18/r19 showed, the paged-in memory lands
  in laundry. At 19,272 KiB that is small against those runs' 0.9 GB.
- **Q3 the Phase 3 pod digest is not predicted.** `pod_workload.py` and
  `pod_fixture.py` are unchanged, but `/usr/bin/python3.9` is in the pod
  rootfs and changed (`729ac37f…` -> `592ccc3a…`, dnf #71 to #75), so
  zq3-r15 to zq3-r28's `34a71569…` will likely not hold. Computing the new
  digest needs Rocky, and this fill had no host contact. Under zq3-r28's
  kept rule the operator explains the digest against zq3-r28's
  `p3-pod-manifest.json` before `build`.
- **Q4 3u4:** the window recipe's toolchain line still exits 1 on the
  missing `sysroot.tar.gz` (not a build input; tracked as 3u4).
- **Q5 first runs:** the daemon `1ff46ea3…`, the kernel `162a8334…` and
  the exporter `4be8a0b9…` have never run. Phase 4 step 1a qualifies the
  daemon; the exporter's first launch is Phase 8. T6 after kt4/8r4, T7 and
  T8 to T11 after a passed matrix have never run.
- **Q6 T10 after T9, the guard budget, T5 deferred, iormesh VMs and drift**
  are as in the [zq3-r28 fill](../20261129-zq3-r28-filled-plan/README.md#findings-and-open-questions)
  (Q3, Q6 to Q9 there).
- **Q7 the Go `-race` run excluded `internal/viewcontrol`**, which alone
  takes over 20 minutes under `-race` on `main` (task 0u4). Under `-race`
  the T1 replay's measured budget check failed (above). That check is
  documented as host-speed dependent.
- **Q8 test findings, not fill inputs:** 9r4's
  `test_unread_worker_diagnostics_are_drained_past_garbage` is a timing
  race under load (above). `internal/controlledruntime` no longer fits
  `go test`'s default 10-minute timeout at high laptop load.
