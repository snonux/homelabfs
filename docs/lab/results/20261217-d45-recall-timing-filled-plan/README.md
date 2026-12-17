# d45 recall-timing diagnostic: filled run inputs (zq3-d45-1, 2026-12-17)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[D45 plan](../../D45-recall-timing-plan.md) · [Run plan](../../zq3-run-plan.md) ·
[Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r40 fill](../20261216-zq3-r40-filled-plan/README.md) ·
[zq3-r40 record](../20261216-zq3-r40/README.md)

These are the run inputs for **d45, the recall-timing diagnostic** (run ID
`zq3-d45-1`; `argv.py` and `host.py` accept only `zq3-…` IDs). It is
**not a zq3 run**: T1-T4 as zq3-r40 ran them, then one
`controller.py diagnose --name mapped-dirty-16` after T4's release (h45),
then Phase 11 and 12. **The diagnostic never counts as T5 or as a zq3
pass**; T5 `mapped-pressure` stays deferred. **T6, T7, T8 and T9-T11 are
"not in scope of this run"**: the sheet has no line for them, no `next`
after T4 and no `lifecycle` line. **The high-water mark stays zq3-r40's**
(T1-T4, T6-T10 and T11 host-exchange, weaker, in one run).

The fill is zq3-r40's reviewed fill (Fable round 1 GO AFTER B1/B2, round 2
GO-READY; zq3-r40 ran every block with it) with the smallest change for
d45, made on the workstation from the **pin commit
`ec0635bc68c8d5874234c8ebd2163bbecc6f31fd`** (`main` with j45 merged;
j45's pins commit `493f2414`; main also gained 7z4 and 8z4, Go only).

**The candidate is j45's manifest `88f79061…`.** j45 pinned it at
`493f2414`; it passed cloud review and is merged on `main` as `ec0635bc`
with no pin or candidate value changed. Every former `PENDING-J45-<NAME>`
placeholder is filled from its generator ([Pins from j45](#pins-from-j45)).
The fill was first refilled on j45's unmerged branch (pin commit
`a5d0b96f`, this branch merged with `j45-d45-candidate`) and then
re-pinned to `ec0635bc`; every check ran again at both
([Checks](#checks)). `bin/pending-check.py` (Phase 0's first line) still
refuses the fill if any placeholder is left.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys: the
facts at 2026-12-17 06:40:42Z (`facts/STAMP` `20261217T064042Z`), with one
read-only iormesh check (clean, exit 0), the Rocky disk check, the hold
scripts' SHA256, podman's lists and the new glibc/Go batch; and one
run-day comparison at 07:23Z, one at the refill (08:41Z) and one after
the re-pin (08:49Z), all rc 0. No VM was started or stopped; no
module, swap, mount, stage, signature, memgate or guard changed. The
staged files and preserved containers of zq3-r35 to zq3-r40, the f2 sink,
iormesh and j45's run root were not touched: before j45 was pinned only
its top-level names were listed once; after it was pinned the refill
read its package, its window build `run-1` and its evidence, read only,
and wrote nothing there. No key file was opened, no
`operator/` content was read, and no `stdout.log` was read.

| | |
|---|---|
| Steps that run, in order | T1, T2, T3, T4 (each with its post-release timing reads), then the diagnostic `mapped-dirty-16` (one OBSERVE before, one after, then the reads), then Phase 11 and 12, then the offline join |
| Not in scope | T5 (deferred), T6, T7, T8, T9, T10, T11 |
| Family mode | **live, `LiveFamilies` 92** (tx4), unchanged |
| Candidate | **j45's** manifest `88f79061…` (daemon `6a367461…`, exporter `05d73364…`, guest kernel `eb36cc33…`, all rebuilt from `80288f37`; j45 merged as `ec0635bc`) |
| Volume | **new**: volume `8a7541cb-…`, sessions `4d8eddfe-…`/`f5355e6e-…` (the refill's bundle, lv4) |
| Run timing | **2026-12-17 (Phase 5 by 21:25 UTC) or later** (facts of 2026-12-17 06:40:42Z; dnf #82); a later day needs the [run-day refresh](#run-day-refresh) |
| High-water mark | **unchanged: zq3-r40's** |

## What changed since zq3-r40

Each item is in the sheet's header list "What d45 changes against
zq3-r40" and at the lines named here by block and label (no line
numbers: they drift whenever the sheet is regenerated).

1. **New candidate parts** (j45). The daemon's digest in the guard argv
   (`guard/guard-argv.json`), the bootstrap plan, Phase 4 step 1a's
   observer check (`sh/p4-observer.py`) and `hpin`; the exporter's pin in
   the spec, runtime config, argv record and `argv.py`; the kernel's
   build ID and release in Phases 3 and 9 and the kernel plan; the batch
   plan's `candidate_manifest_sha256` and `controller.py`'s `FD_ATTR`;
   the window build's `controlledruntime.test` and `fdescfs-namespace`.
   All carry j45's values now ([Pins from
   j45](#pins-from-j45)). c45's **LedgerSchema 4** (OBSERVE's
   `controller.recall_timings`) is read only by the offline join; **6z4's
   normalnode wiring is in the daemon and off** (the runtime config
   enables none of it).
2. **Pre-window checks (plan section 6).**
   - **6.2**, the exporter file right after READY: Phase 8 block 4b,
     `xread p8-ready`: 32768 bytes, header and end
     generation equal.
   - **6.1**, the guest file in Phase 9: `gread p9 --first`
     after `xread p9`: `0400 root root`, `records=N` equal in
     header and end line, `failed=0`, N ≥ 10. **The pass rule is
     `sh/d45-timing.py`'s `pass_6_1`.** **A miss is never a stop:** the
     run goes on, the miss is a finding against f45, and the join takes
     the plan's "Without f45" branch (`f45: false`, stage C+D as one
     stage).
   - **6.5**, Rocky's update of 2026-12-17: the facts carry dnf #82
     (glibc 2.34-290.el9_9.2 → .3, golang 1.27.4 → 1.27.5; no kernel,
     python3, podman or crun; `needs-restarting -r` rc 1 for glibc), and
     Phase 12 adds `rpm -q glibc golang` and `needs-restarting -r`
     (Phase 12, `p12-glibc-golang.txt`; expected the two NEVRAs and
     rc 0 after the window's reboots).
3. **The extra reads.** `session.sh`'s new `xread LABEL` and `gread LABEL
   [--first]`, only at quiet points (no recall open): Phase 8 after READY,
   Phase 9, after each case's post-release OBSERVE (`xread tN`, `gread tN`
   in Phase-10 blocks 3 to 6), after the diagnostic's after OBSERVE, and in Phase 11
   after the runtime's SIGTERM (step 4c, `xread p11-after-sigterm`,
   `gread p11-last`) and after the bhyve child is gone (step
   6a, `xread p11-final`).
   - `xread`: one f3 session under `timeout -k 5 15`, f3 `date` and the
     f3 CLOCK_REALTIME µs before and after one `dd bs=32k count=1` read,
     the workstation clock before and after the session (`.local`, the
     join's clock bracket); one re-read only on a generation mismatch.
   - `gread`: one Rocky root session under `timeout -k 5 45`, `chronyc
     tracking` before and after the one `cat` (the guest's skew), the f3
     clock right after (the read's end bound).
   - Each copy is saved by `sh/d45-timing.py` as a new 0600 file whose
     name carries its SHA-256 (`$E/timing/exporter-LABEL-TRY-<sha>.txt`,
     `guest-LABEL-<sha>.txt`). **Phase 11's tar copy is never used**
     (f45: equal generations in a tar copy do not prove an intact copy).
   - Tool timeouts: `xread` at least 60 s, `gread` at least 90 s (rules).
4. **The diagnostic step** (Phase-10 block 7): `gbudget diag`
   (h45: 425 s, charged alone, latest start launch + 2875 s, a STOP names
   phase11), `obs $RT obs-diag-before`, `$CTL diagnose --output $OUT
   --sha256 $B --name mapped-dirty-16`), the workstation clock
   at its end (`diag-end-local.txt`), the after OBSERVE (`obsfile
   obs-diag-after`), `xread diag`, `gread diag`, the status lines
   (`diagnostic` state `completed`, `zq3_counts` False, `deferred`
   mapped-pressure, `syscall_batch_success` True) and a count-only token
   grep of the step's `stdout.log`. The batch template carries the plan
   key `diagnostic` (name `mapped-dirty-16`, a printable reason) with
   `mapped-pressure` deferred. There is no T6-T11 line.
5. **Rocky's 2026-12-17 update.** dnf #82 is in Phase 1's facts and in
   `sh/n1-gate.py`'s `FACTS_TOP` (82, "2026-12-17 00:55"); the nightly
   gate says GO on it (`scratch/gate-tests.py`, 31 checks ALL-OK).
   **The T7 pod lines are dropped**: Phase 3's pod manifest, build and
   preflight (`PM=skip`, Phase 3), the rehearsal's pod leg (`p5ok
   select` needs five passes), T7 and its waits. `pod_fixture.py` pins
   Python's closure including `libc.so.6`, which #82 replaced; T7 is not
   in scope, so nothing is re-pinned for it. **No pin depends on Rocky's
   Go** (the grep in [Checks](#checks)).
6. **zq3-r40's lines unchanged otherwise.** **OD-1 fixed:** the Phase 8
   `L` line now persists `L` into `vars.env` itself (Phase 8:
   `L=$(…) && printf '%s=%q\n' L "$L" >> $D/vars.env; echo "$L"`). Long
   lines keep the rules' `nohup`-and-poll form (zq3-r40 review B2),
   `diagnose` included.
7. **The join after the window** (section "After the window: the d45
   join"): `bin/d45-join-inputs.py` builds the
   `homelabfs-d45-recall-timing-inputs/1` manifest from `$E`,
   then h45's `recall_timing_join.py --inputs … --inputs-sha256 …
   --record $E/d45-join.json --table $E/d45-join.txt`. Both
   write new files only (`O_EXCL`, 0600). Offline, workstation only.

Smaller carried changes: the Phase 0 list pins `bin/pending-check.py`,
`bin/p10-dryrun-d45.py`, `bin/d45-join-inputs.py` and
`recall_timing_join.py`; the Phase 10 dry run is `bin/p10-dryrun-d45.py`
(below); Phase 11's ETIMEDOUT scan reads only the release logs; the run
log template has d45's lines (T6-T11 one line, "not in scope of this
run"); the run-day items list only what applies to d45; the Phase 1 pod
runtime check stays as the package hold's check.

## Pins from j45

Each name below was a `PENDING-J45-<NAME>` placeholder until j45 was
pinned. The refill (2026-12-17) set each from its generator, read from
j45's files or the generator's output, never typed; `pins.json`'s `j45`
section holds the full values. `bin/pending-check.py $D` lists no line
left. j45 (pins commit `493f2414`, branch head `d25f53c0`) passed cloud
review and is merged as `ec0635bc` with no pin changed, so every value
below stands as first filled.

| Name | Value | Generator |
|---|---|---|
| MANIFEST | `88f79061489ab26150d1bc2c96dbd6457d11b974a66407046a49884efa900a0d` | j45's package `manifest.json` (194 files); checked by `scratch/make-kernel-plan.sh`, `scratch/check-plans.sh` |
| DAEMON | `6a367461147c79ac832e5bf5f5ab76c651605329ed63b824117998aaa5421e8c` | j45's `freebsd/hfs-controlled-runtime` (= window build `run-1`'s); `derive-templates.py`, `sh/p4-observer.py` |
| EXPORTER | `05d7336440de3c6d7141c7f325243127d03ffdeccc32b61c7a975bd877c0255e` | j45's `freebsd/bhyve`; `scratch/make-spec.py`, `argv.py` at the pin commit |
| BZIMAGE | `cccb06d5482ee35f6f62a44488afd3bcd732d3f72f1a3b02989e74cb586d58db` | j45's `linux/bzImage`; `scratch/make-kernel-plan.sh` |
| KERNEL-BUILD-ID | `eb36cc33ceeb1a039a542f72dba52b846b64a442` | `readelf -n` of j45's `linux/vmlinux` |
| KERNEL-RELEASE | `6.1.190-hfs-xz3` | j45's `linux/kernel.release` (unchanged) |
| KERNEL-PLAN | `b1e2b0e0d6d6eae5ae1e469a9836526f0d37cdf45bf3209062d945af5d59b81f` | `scratch/make-kernel-plan.sh` |
| ROCKY-KERNEL | `668850261d786d1985c20a607cd69160f8cd61f92e7ce62dab800089b18fd4a1` | `rocky_kernel.py` at `ec0635bc` (ADMITTED `88f79061`) |
| CONTROLLER-PY | `2537b3d65a2f907cdb01a88ec76e28571d03c14c3225170a709697f20c849923` | `controller.py` at `ec0635bc` (`FD_ATTR` `88f79061`) |
| ARGV-PY | `7c6b563881f8f75924c4d6885e12844ed6fb809bdd2f294392518955003e5dae` | `directlaunch/argv.py` at `ec0635bc` (exporter pin `05d73364`) |
| CONTROLLEDRUNTIME-TEST | `2fed210b4b8c402ffd52fda11cfbaedf4bed45f9ae6134827a8dc00d12e86b0d` | j45's window build `run-1`; `scratch/window-pins.sh` |
| FDESCFS-NAMESPACE | `504de12e86eb6716ee758b91ee0077eb76872e812e6ab809993221739eb16d71` | j45's window build `run-1`; `scratch/window-pins.sh` |
| WINDOW-PINS | `2c7082140fc8c91540edd829bc010773ade80d602e8495bddc6fcfae04c58046` | `scratch/window-pins.sh` |
| SESSION0, SESSION1 | `4d8eddfe-5d20-4243-b4aa-6f07b83e3345`, `f5355e6e-8f15-4913-b0a7-fe2ff9f27bf4` (volume `8a7541cb-0ac6-4b37-bc0e-2a16d6b9ba21`) | `scratch/make-bundle.sh` |
| RUNTIME-CONFIG | `528c40a4873280ba07a8f1ea6bef954e2f0693735c6b2443b7e5294957879a06` | `scratch/make-bundle.sh` (`LiveFamilies` 92) |
| VOLUME-INIT | `bc60c3152abaeadfc0e71fed5177350f956b31c34a853a35c59a02ddd56c36a1` | `scratch/make-bundle.sh` |
| REQUEST-TEMPLATE | `2d051dd120acace1b80ab39a45c98c8570062e3342441d9efa309e7ee26fb784` | `scratch/make-bundle.sh` |
| ARGV-RECORD | `31c05b72efe09306a7c7071288b9ee3c72f2d6e877b257f7b70825befb76c88f` (args `e9f3f167…`) | `scratch/make-argv.sh` |
| BOOTSTRAP-PLAN | `10b063d3fafc078bd06b93ca81d7b9cdb23745d132212c7bf7dc4b4f26f18522` | `fill_plan.py bootstrap` in `scratch/check-plans.sh` |
| F3-STAGE-TAR, ROCKY-STAGE-TAR | `12bf22fbb1cba11c540b872273e544f824755f7ab39c1a79c90374d74c835003`, `2be02f30f3909ceef2528769b14831a24e35d704096c6206eb111f67adbabacf` | `build-stage.sh` after `scratch/set-stage-pins.py`; `scratch/verify-stage.sh` |
| G45 | `true` | j45's report (g45 is in the daemon) |

Also refilled from these: the batch template `23d4d05a…`, the bootstrap
template `13daacc3…`, the guard argv `cc9b32ed…` (`derive-templates.py
--replace`), `sh/p4-observer.py` `381a0a16…`, `session.sh` `fd2ddf73…`,
the sheet and `pins.json`.

**build-stage.sh's 35 `put` pins:** `scratch/set-stage-pins.py` changed
12 and kept 23. Changed: `argv.py` (`361999e4` → `7c6b5638`), the
exporter (`4be8a0b9` → `05d73364`), `controlledruntime.test` (`a6d29576`
→ `2fed210b`), `fdescfs-namespace` (`3dd8f2cf` → `504de12e`), the daemon
(`597d6ad7` → `6a367461`), the argv record (`254f9ba3` → `31c05b72`),
`volume-init.json` (`6c031763` → `bc60c315`), the runtime config
(`3cdd049c` → `528c40a4`), `rocky_kernel.py` (`52a64439` → `66885026`),
the kernel plan (`5c27b24a` → `b1e2b0e0`), `bzImage` (`067fae10` →
`cccb06d5`) and `System.map` (`43454b69` → `623f4494`). The five modules,
`Module.symvers` and the config are byte-identical to r38's and r39's
(j45's evidence), so their pins did not move.

**The pin commit `ec0635bc` against `d1f6edde`:** j45's merge changes
`controller.py` and `rocky_kernel.py` (`ADMITTED`/`FD_ATTR` `88f79061`,
`9cd7f951` into `SUPERSEDED`), `argv.py`'s `EXPORTER_SHA256`, the window
`pins.json` and `build-record.json`, the window recipe's default, the
testdata spec's exporter pin, `lib9p/owned-inputs.json`, the linux9p
harness compatibility files, their tests and READMEs, and adds j45's
evidence. `observer_key.py` and the probe `installed.py` did not change
(okpin and `PROBE_SHA256` stay).

**Every `tools/` file that differs between the provisional pin commit
`a5d0b96f` and `ec0635bc`** (two; neither is staged, pinned or run by
this fill, grep of the sheet, `session.sh`, `build-stage.sh`, `sh/` and
`bin/`): `tools/integration/linux9p/test_harness_compat.py` (the
orchestrator's test-only edits from j45's review notes 2 and 4) and
`tools/integration/artifacts/evidence/xz3-20261217-d45/README.md` (one
sentence: no `-race` run was required). `docs/lab/zq3-fdescfs-window/`
and the runtime-prep testdata spec are byte-identical. **Go:** `ec0635bc`
also carries 7z4 and 8z4 (`internal/admin`, `internal/normalnode`,
`internal/recovery`; off by default, not in the candidate). `go list
-deps` at `ec0635bc` shows that both `hfs-runtime-prep` and the signer
link those packages, so a rebuild at `ec0635bc` would not be the
candidate's source: **both stay this fill's builds at `80288f37`**, the
candidate daemon's own source (decision below). Re-run at `ec0635bc`
with byte-identical results: `set-stage-pins.py` (0 changed, 35 kept),
`verify-stage.sh` (same tarballs, 35/35), the kernel plan (`cmp` equal;
r39 refuses), the window pins (`cmp` equal), `check-plans.sh` (same
filled plan and output), the observer check.

## Decisions (the safe default each time; recorded on d45)

- **Run ID `zq3-d45-1`** (`argv.py`/`host.py` accept only `zq3-…`); guard
  root `/var/tmp/hfs-20261217-zq3d45-fdq`, `R=/var/tmp/hfs-validation-xz3/zq3-d45-1`,
  `G=/var/tmp/hfs-zq3-zq3-d45-1`.
- **No guard-budget change for the T1-T4 reads.** Each case's two reads
  take up to about 100 s (15 s + 45 s timeouts, two sessions) inside the
  case's own slack; the worst case spends up to about 60 s of the reserve
  (open risk 5). h45's `diag` row (425 s) already charges the
  diagnostic's two reads.
- **The T7 pod lines are dropped and `PM=skip`.** The Phase 1 pod-runtime
  check stays: it is the package hold's check. The stage tarball still
  carries zq3-r40's pod sources; nothing runs them.
- **The Phase 0 `requests` line stays** although Phase 8 no longer runs
  `p10-requests.py`: `check` and `requests` are one pair in the doc.
- **The p10 dry run is a wrapper in `bin/`** (`p10-dryrun-d45.py`): the
  committed `p10-dryrun.py` requires T6-T11 and is unchanged; the wrapper
  loads it from `$S`, replaces the post-T4 part with the diagnostic step,
  answers the diagnostic dispatch in h45's unit-test shape, synthesises
  f45 files for every read, runs every other read line of the sheet, and
  refuses any `next`, `lifecycle`, T6-T10 gate or pod line after T4.
- **`pending-check` is in `bin/`** and runs first in Phase 0.
- **Phase 11's ETIMEDOUT scan** reads only the release logs (no lifecycle
  or T6-T8 file exists).
- **The join's inputs** (`bin/d45-join-inputs.py`): every saved OBSERVE
  is one read, in sequence order, labelled by its file name; the timing
  copies attach to the OBSERVE taken right before them (p9, tN's
  post-release, diag's after). Phase 8's and Phase 11's reads have no
  OBSERVE of their own and are not join reads. Workstation windows map to
  f3 time with the offset that the `xread` sessions bracket, **widened,
  never narrowed**; the step's end uses the **lower** offset bound (an
  earlier end only makes the join's clock check stricter).
- **`f45` is true only if both 6.1 and 6.2 passed**; otherwise false
  ("Without f45"). **`g45` is a candidate fact** (`--g45 true`: j45's
  daemon carries g45).
- **The step is null** unless the controller's state has the diagnostic
  entry and its `stdout.log` holds no `release_token` and no
  `payload-retained` (the builder counts bytes and never prints them),
  with both step OBSERVEs and the diag guest read present.
- **The join is evidence, never a gate**: its record says diagnostic,
  not acceptance; `controller.py` and `correlate.py` never read it.

Decisions at the j45 refill (the safe default each time):

- **Refill first on j45's branch, then re-pin** (the orchestrator's
  instruction): the provisional pin commit was the merge `a5d0b96f`;
  after j45 merged, the fill was re-pinned to `main` `ec0635bc` (the
  head of `main` at the time) and every check ran again.
- **`hfs-runtime-prep` and the signer stay the builds at `80288f37`**
  (re-pin decision): `ec0635bc` adds 7z4's and 8z4's Go, which both
  tools link (`go list -deps`); keeping the candidate daemon's own
  source for them avoids pairing the run's signer with code the
  candidate does not carry. 7z4 and 8z4 are off by default and not in
  the daemon `6a367461`.
- **New negatives for the superseded r39 candidate** (run in zq3-r39 and
  zq3-r40; `SUPERSEDED` since j45): `9cd7f951` in the batch synthetic
  (`scratch/synth.py` mode `r39`), the kernel plan, and the bootstrap
  plan (manifest, zq3-r40's kernel plan, the daemon `597d6ad7`), and r39's
  window artifacts (`host-r39.sha256`); each refuses.
- **`scratch/window-pins.sh` was rewritten for d45**: the ported copy
  still targeted zq3-r40 from the zq3-r39 fill; the rewrite renames
  zq3-r40's synthetic inputs to zq3-d45-1 and sets this run's three
  artifact lines to j45's window build.
- **Three carried sheet notes were rewritten** (`hand_tail.py`): they
  named zq3-r40's exporter `4be8a0b9` as the one zq3-r29 to zq3-r31 ran;
  the hash table moves that hash to j45's exporter, which would have made
  them false. They now say j45's exporter runs for the first time and
  keep the history true.
- **Comments that name `d1f6edde` as history stay** (`bin/sign_watch.py`,
  `scratch/take-facts.sh`, `scratch/build-tools.sh`): they are true, and
  changing `sign_watch.py` would move a pinned helper for no gain.
- **`sh/p4-observer.py` was checked against zq3-r34's real records**
  (`scratch/p4-observer-check.sh`): renamed to zq3-d45-1 with j45's daemon
  it passes; with the r34, r38 or r39 daemon, or unrenamed, it refuses.
  **j45's daemon `6a367461` has never run on f3**: Phase 4 step 1a's
  observer check in the window is its first real qualification.

## Checks

All on the workstation, Python with `-B`, heavy steps in `systemd-run
--user --scope -p MemoryMax=2G -p MemorySwapMax=0` after a MemAvailable
check (about 26 GiB available each time). **Every check was rerun at the
j45 refill** on the provisional pin commit `a5d0b96f`, **and again after
the re-pin** on `ec0635bc` (the snapshot is its `git archive`); the
results below are `ec0635bc`'s where they differ; the outputs are under
`scratch/` (`*-ec06.out` for the re-pin).

| Check | Result |
|---|---|
| `bin/pending-check.py $D` | **rc 0, "pending-check: none"**; negative: a copy with the daemon placeholder put back in `sh/p4-observer.py` gives rc 3 and names the line (before the refill: rc 3, 125 lines, as intended) |
| `scratch/make-bundle.sh` | rc 0; the spec differs from zq3-r40's only in `Exporter.SHA256` (`05d73364…`; the committed testdata spec carries the same pin at `ec0635bc`); `LiveFamilies` 92 in the spec and the runtime config; volume `8a7541cb-…`, sessions `4d8eddfe-…`/`f5355e6e-…`; no key opened (`OperatorPrivateKeyRead` false) |
| `scratch/make-argv.sh` | rc 0; `argv.py verify` true, `check-argv` true; against zq3-r40's record only the run ID, sessions, launch facts, UEFI vars and the exporter `05d73364…` differ |
| `scratch/make-kernel-plan.sh` | rc 0; plan `b1e2b0e0…` (kernel `eb36cc33…`, bzImage `cccb06d5…`, release `6.1.190-hfs-xz3`, stock `741.35.1`); file names equal zq3-r40's, only `System.map` and `bzImage` hashes moved; every plan file matches the package; **negatives: the r39 (`9cd7f951`), r38, r35 and r32 manifests all refuse** (rc 2, no plan written) |
| `scratch/window-pins.sh` | rc 0; committed pins differ from zq3-r40's only in j45's three artifacts, which equal window build `run-1` and the package daemon; pins `2c708214…`; the synthetic fill passes with j45's artifacts; **r39's (`597d6ad7`/`3dd8f2cf`/`a6d29576`) and every older run's artifacts refuse** ("pinned artifact differs or missing"); modules loaded refuses |
| `derive-templates.py --replace` | no placeholder left; batch `23d4d05a…`, bootstrap template `13daacc3…`, guard argv `cc9b32ed…`; lock-probe and pod templates unchanged |
| `scratch/check-plans.sh` | bootstrap: the template refuses before filling (no ssh fact), F1 fills plan `10b063d3…`, `bootstrap.py check` rc 0; batch: the template refuses (probe pin), the synthetic plan passes (four cases, mapped-pressure deferred), **the r39 manifest `9cd7f951` and all 16 older manifests refuse ("superseded xz3 candidate: use the d45 rebuild (88f79061…)")**, the shape negatives refuse (the pre-bl4 `no-fd-attr` shape passes, as at zq3-r40: valid, but not this run's plan); guard argv equals `bootstrap.py`'s and passes `runtime-guard.py`'s `check_command`; pod negatives as zq3-r40's (the d45 template accepted, every stale fixture pin refused, zq3-r37's runtime refused); bootstrap negatives: **r39's manifest, zq3-r40's kernel plan and r39's daemon `597d6ad7` refuse**, with every older one |
| `scratch/p4-observer-check.sh` | zq3-r34's real Phase 4 records renamed with j45's daemon: `pass` true; with the r34, r38 or r39 daemon or unrenamed: refused |
| `scratch/set-stage-pins.py`, `build-stage.sh`, `scratch/verify-stage.sh` | 12 pins changed, 23 kept (listed above); f3 `12bf22fb…`, Rocky `2be02f30…`; a second tar gives the same hashes; 35/35 extracted files match; f3 entries 0/0 only, no parent entry; the changed files against zq3-r40's stage are exactly j45's candidate files, `argv.py`, `rocky_kernel.py`, the argv record, `volume-init.json`, the runtime config and the kernel plan |
| Phase 0 block 1 (all lines but `pending-check`, run with `session.sh`'s `hpin` and `okpin`) | rc 0 throughout: `argv.py verify` and `check-argv` true; `bootstrap.py check` rc 0; `check-retained9p.sh check` four cases; `/usr/bin/ssh` `d4c70b09…`; **`sha256sum -c` of the 19 pins all OK**; csh lint rc 0; `fill-helper-pins.py check` 26 helpers, 4 pins, 0 findings; **`requests` rc 0, `pass` true** with the three request names; `LiveFamilies` true; **`p10-dryrun-d45.py run` on the real fill: `pass` true, 14 lines, `findings` []** |
| `f3-csh-lint.py run-sheet.md session.sh` | rc 0, no finding |
| text3 (`unshare -rn python3 -B scratch/text3-tests.py`) | 15 tests OK |
| text4 (`unshare -rn python3 -B scratch/text4-tests.py`) | 12 tests OK |
| step 8 (`scratch/step8-sheet-d45.py snapshot/tools/lab run-sheet.md`) | rc 0; restore places 6, ungated 0 |
| `scratch/gate-tests.py` (n1-gate on #82) | ALL-OK, 31 checks |
| `scratch/budget-tests.py` (guard-budget with `diag`) | ALL-OK, 62 checks; `diag` latest start + 2875, STOP then phase11, charges 425 alone |
| `scratch/join-inputs-tests.py` | 5 tests OK |
| `scratch/d45-timing-tests.py` | 15 cases, 0 failures |
| `scratch/runday-compare.sh` + `runday-diff.py` (08:49Z after the re-pin; also 07:23Z and 08:41Z) | rc 0: 0 CHECK lines, all 10 verdicts OK (#82, stamp 2026-12-17, boot `c8b44230-…`, PID 60974, ids 34/35, holds, no zq3-d45-1 container, glibc .3 and golang 1.27.5, swap 0) |
| Rocky Go grep (`scratch/rocky-go-grep.out`) | **no pin depends on Rocky's Go** (unchanged by the refill: no Go file moved) |
| retained9p unittests (snapshot `ec0635bc`; also at `a5d0b96f`) | 722 tests OK (1 skipped) each time |
| tools/lab unittests (snapshot `ec0635bc`) | 693 tests, 692 OK (4 skipped); the one error is `test_fill_delta`'s git check (the snapshot is a `git archive`, not a checkout); `test_fill_delta` in the worktree, whose `tools/lab` equals `ec0635bc`'s: 27 tests OK |
| `cmp` private and public | all identical (`scratch/cmp-public.py`) |

## Open risks

1. **f45's guest file has never been read on a real boot.** 6.1 is the
   first time; a miss is a finding and the "Without f45" branch, never a
   stop.
2. **j45's kernel and exporter have never booted** on the lab, and j45's
   daemon has never run there: Phase 4 step 1a qualifies the daemon first;
   READY or `usable` failing is a finding against the new candidate.
3. **LedgerSchema 4's first lab use** (c45): OBSERVE replies carry
   `controller.recall_timings`; only the offline join reads it.
4. **6z4's normalnode wiring is in the daemon but off**; nothing in the
   runtime config enables it.
5. **The T1-T4 reads are not charged by the guard budget** (rechecked
   at the refill against the SLOWEST recorded T1-T4 over zq3-r36 to
   zq3-r40, not zq3-r40's, as the observer asked). Each case adds one
   `xread` (two f3 sessions of at most 15 s) and one `gread` (Rocky at
   most 45 s, the f3 clock at most 20 s): up to about 100 s per case,
   400 s for T1-T4.
   - **Recorded T1-T4 (T1 gate to the end of T4's block):** zq3-r36
     1,263 s (08:38:44-08:59:47Z, T4 done at launch + 1447 s; the
     slowest), zq3-r38 1,071 s (+ 1226 s), zq3-r39 about 16 min (about
     + 1200 s, minute resolution), zq3-r40 1,061 s (+ 1234 s); zq3-r37
     stopped in T1. The slowest single case was zq3-r38's T1, 376 s of
     its 1,066 s charge.
   - **On zq3-r36's timeline with the full 400 s of reads:** T4's gate
     at about + 1477 s (latest start + 2199 s: about 720 s to spare), T4
     and its reads done at about + 1850 s, `gbudget diag` at about
     + 1850 s (latest start + 2875 s: about 1,025 s to spare). No
     recorded timeline comes near the reserve.
   - **The reserve is reached only on the worst-case path**: T4 starting
     at its latest start and running its full 1,101 s charge ends at
     + 3300 s, the reserve's start; its two reads then run inside the
     reserve, **up to about 100 s by the tool bounds, not the about 60 s
     stated before the refill** (corrected here). That leaves the 300 s
     reserve at least about 200 s for the case-failure capture and Phase
     11's SIGTERM. For T4's reads to reach the reserve at all, T1-T4 and
     their reads must end after about + 3200 s: the cases alone would have
     to take about 2,600 s from the T1 gate, about twice zq3-r36's 1,263 s. T1-T3's reads are seen by the next case's gate (a late
     gate says STOP), and the diagnostic's reads are charged in `diag`'s
     425 s.
6. **The join builder has run only on h45's synthetic scenario**, never on
   real evidence; its decisions are conservative (widened windows, lower
   end bound, step null on any doubt).
7. **Rocky's `/home` is 97 % full** (5.2 GB free); the run writes under
   `/var/tmp` and `/root` on `/` (45.7 GB free), as zq3-r40 did.
8. **The signer and `hfs-runtime-prep` are older than the pin commit**:
   they are the builds at `80288f37` (the candidate's source), while
   `ec0635bc` adds 7z4/8z4 Go they would link if rebuilt. Both are pinned
   by hash (`hpin`, `sign_watch.py`), so a different build is refused.
9. **j45's daemon `6a367461` has never run on f3**: the f3 observer check
   (Phase 4 step 1a, `sh/p4-observer.py`) in the window is its first
   real qualification; on the workstation it passed only on zq3-r34's
   renamed records.

## Reviewer checklist

**Fable review GO AFTER C1; C1, N9 and N10 applied; N1-N8 are run-day notes**
([report](/home/paul/tmp/claude/d45-review/REPORT.md), private; C1: the
sheet line numbers dropped from this README; N9: `controller.recall_timings`
credited to c45 in the sheet and `pins.json`; N10: the late chrony fact
published).

- The sheet runs no T6-T11, `next` after T4 or `lifecycle` line
  (`bin/p10-dryrun-d45.py`'s FORBIDDEN check; grep `--step`, `$CTL next`).
- The diagnostic block (Phase-10 block 7) matches the plan's order:
  `gbudget diag`, before OBSERVE, `diagnose`, end stamp, after OBSERVE,
  `xread diag`, `gread diag`, status lines, token count.
- Each `xread`/`gread` stands only at a quiet point; none in a case's
  open window; Phase 11's after the SIGTERM; the tar copy never used.
- A 6.1 or 6.2 miss is never a stop anywhere in the sheet.
- The L line persists `L` (OD-1).
- No pin depends on Rocky's Go; dnf #82 is expected everywhere.
- **The re-pin to `ec0635bc`**: every `tools/` file that differs from
  the provisional `a5d0b96f` is accounted for (two, neither used), and
  the Go tools stay the `80288f37` builds ([Pins from j45](#pins-from-j45)).
- Every former `PENDING-J45-<NAME>` is filled from its generator (the
  table in [Pins from j45](#pins-from-j45)),
  and `pending-check` gives rc 0, "none".
- **j45's harness results** (j45's evidence README): `controlled`
  passed (rc 0, 32 s); `controlled_received --scenario both` passed
  (rc 0, 3,879 s, all 33/33); no f45 defect was found.
- **The daemon `6a367461` still needs the f3 observer check in the
  window** (Phase 4 step 1a): it has never run on f3.
- **The timing reads' reserve risk is checked against the slowest
  recorded T1-T4 over zq3-r36 to zq3-r40 (zq3-r36's 1,263 s), not
  zq3-r40's** (the observer's point; open risk 5, which also corrects the
  earlier 60 s figure to about 100 s on the worst-case path).
- The superseded r39 candidate (`9cd7f951`, its daemon `597d6ad7`, its
  window artifacts, zq3-r40's kernel plan) refuses in every checker
  ([Checks](#checks)).
- The join builder's decisions are the safe side; it reads no
  `stdout.log` content beyond a byte count.
- The private fill's hits for zq3-r40/r39 are history ([Grep
  accounting](#grep-accounting)).

## Grep accounting

Grep over the private fill after the refill (excluding `snapshot/` and
`scratch/`, never `operator/` or `bundle/keys`) for `zq3-r40`, `r40`,
zq3-r40's volume `864d5558` and sessions `8bb5c73c`/`4c26d8e4`, the r39
candidate (`9cd7f951`, `597d6ad7`, `04b09fb2`, `4be8a0b9`) and
`zq3-r39`:
- **zq3-r40's volume and sessions: no hit** outside this README's own
  list of them.
- `run-sheet.md`: 110 `r40` and 38 `zq3-r39` hits, and 21 r39-candidate
  hits. In the carried history (Execution notes to N1) and the kept
  review notes they are history; outside it each names what zq3-r40 did
  (its restore, modules, leftovers, the qualified daemon, the comparison
  facts), what d45 keeps from it, or a superseded value that must refuse
  (the refill's notes: br4's exporter ran in zq3-r29 to zq3-r40; r39's
  daemon fails the observer check). None is an executable value of this
  run (`make-sheet-d45.py --review`, 274 lines read).
- `session.sh` (8), `derive-templates.py` (7), `sh/n1-gate.py` (5),
  `sh/p4-observer.py` (3), `sh/p10-t9-quiesced.py` (2), `sh/p0b-swap.py`,
  `sh/p1-f3.sh`, `sh/p5-recheck.py`, `sh/recalls.py`: comments naming
  zq3-r40/zq3-r39 as the source or history; `derive-templates.py` reads
  zq3-r40's templates as its source.
- `build-stage.sh` (3): its header names the zq3-r40 script it was ported
  from and zq3-r40's staged files; **its 35 `put` pins are j45's and this
  fill's** (`scratch/set-stage-pins.py`).
- `stage/`: the committed tools as staged (`argv.py`, `rocky_kernel.py`:
  their superseded lists and history comments; `pod_fixture.py`,
  `pod_workload.py`: comments).
- `fdescfs-synthetic/host-r39.sha256`: the r39 artifacts, a negative
  input that must refuse.
- `facts/`: zq3-r40's restore and leftovers as Rocky reports them
  (`rocky-phase1`, `rocky-disk`, `rocky-podman-r38-r40-names`).
- `pins.json` (2): the high-water mark (zq3-r40's) and a facts file name.

## Run-day refresh

The facts are of 2026-12-17 06:40Z. **The run is on 2026-12-17 (Phase 5
by 21:25 UTC) or later.** Rocky's `dnf-automatic` runs every night at
22:55 UTC (the t35 hold keeps `kernel*`, `podman*` and `crun*`; glibc and
golang are not held, so #82 went in). A run on a later day has at least
one nightly run between these facts and the run, and the newest
transaction may then be #83 or later. Do not rely on the nightly run
having found nothing: the run day compares, quickly and by script.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat <pin commit> <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (Paul's standing approval; no per-run
   GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261217-d45/d45-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`, each
changed line `expected` (clocks, uptime, memory and disk figures, the
timer and journal lines, process counts, the other-netns PID, the stamp's
mtime and bare date, the launch facts' own collection processes, zrepl's
transient `zfs` processes) or `CHECK`, then ten verdicts: dnf newest #82;
the stamp is today's local date; boot `c8b44230-…`; bhyve PID 60974 with
lstart `Wed Dec 16 20:03:06 2026`; module ids 34/35; the hold scripts
`ab71de6c…` and `51584506…`; no zq3-d45-1 container in Rocky's default
podman storage; glibc 2.34-290.el9_9.3 and golang 1.27.5-1; swap 0 used.
**rc 0 means no difference: go to step 5.** The fill's own runs at 07:23Z
and, at the j45 refill and its re-pin, 08:41Z and 08:49Z gave rc 0.

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#82) | **#83 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (a `kernel` package installed): the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` | a reviewed update (the package hold's check; d45 runs no pod) | the Phase 1 pod-runtime line's expectations, then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (60974), start time (2026-12-16 20:03:06Z) and boot ID (`c8b44230-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop: the safest default (no run) | its pin in Phases 1, 4, 5x and 12 |
| `needs-restarting` (rc 1 for glibc at the facts) | anything other than glibc: a reviewed update | none (recorded) |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`e37f886c…`):** a new fill and its
  review. Changed UEFI vars also need a new argv record. After an f3
  reboot both modules are gone, which changes D1 and Phase 1a;
- **a changed f3 `ssh`:** update the affected plan and its pins, then get
  it reviewed;
- **changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed;
- **a module state other than both loaded, or swap in use after Phase
  0b:** the stops in Phase 1 apply;
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

**Step 4, the small reviewed update when dnf #83 (or later) changed
nothing pinned** (only the `dnf newest` verdict says `DIFF`; the only
`CHECK` lines are the new dnf rows; no pinned package — `kernel*`,
`python3*`, `podman`, `crun`, `conmon`, `containers-common` — and no new
`needs-restarting` line): record `rocky 'dnf history info <ID>'`; set
`FACTS_TOP` in `$D/sh/n1-gate.py` and its comment; regenerate
`session.sh` with `scratch/make-session-d45.py` (it prints the new
hash); generate the sheet again (`scratch/sheet/make-sheet-d45.py`, with
the #82 texts moved to #<ID>) and `pins.json`
(`scratch/make-pins-d45.py`); update `scratch/runday-diff.py` and
`scratch/gate-tests.py` to #<ID>; rerun `gate-tests.py`,
`fill-helper-pins.py check` and `requests`, `f3-csh-lint.py`,
`p10-dryrun-d45.py` and the sheet's Phase 0 block 1; publish and get it
reviewed before step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the
nightly run, and later than 21:25 UTC on the run day. Phase 2 does not
start before then either. **The sheet's fixed UTC cutoffs assume winter
time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes (127 fill files, 13 tools,
and the `j45` section: each of the 23 former placeholders with its
value and generator). The main ones now:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot | `ec0635bc68c8d5874234c8ebd2163bbecc6f31fd` (`main` with j45 merged; j45's pins commit `493f2414`; provisional refill at `a5d0b96f`) |
| `recall_timing_join.py` / `guard-budget.py` | `ad4a33e79d533057dfb205e748d64bad6275b411167269308a4c23f7b77fabad` / `d08f4a7cff30cf07bfd288f562f55baa5073860032d77d077b1c49719ea42d85` |
| `controller.py` | `2537b3d65a2f907cdb01a88ec76e28571d03c14c3225170a709697f20c849923` (j45's `FD_ATTR` `88f79061`; h45's was `e088c915…` at `d1f6edde`) |
| `bin/pending-check.py` / `bin/p10-dryrun-d45.py` / `bin/d45-join-inputs.py` | `7809fc68…` / `e6325b34…` / `f6ddbf37…` |
| `sh/d45-timing.py` | `0be2ff27…` |
| `hfs-runtime-prep` / signer | `57331e37…` / `9d1efd42…` (this fill's builds at `80288f37`, go1.27.4) |
| watcher `bin/sign_watch.py` | `ad561d9c…` |
| `session.sh` | `fd2ddf7357d37bf1b986ce5805ca35d1797e27c2cac0c02242f4e7a7d19c0968` |
| `sh/p4-observer.py` | `381a0a16fc7dd197026662563b0a704ea217df52b8ad8fb1f30312ae57de439b` (daemon `6a367461`) |
| Candidate, bundle, argv, kernel plan, window pins, stage | [Pins from j45](#pins-from-j45) |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261217-d45/d45-fill/operator/operator-signing-key`.
The `0700` directory was never opened by the fill. The orchestrator copies
the key there only after this fill's review passes, and removes the copy
in Phase 12 block 3 and on every stop path after the copy.
