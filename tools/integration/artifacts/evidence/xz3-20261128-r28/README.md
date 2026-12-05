# xz3 r28 rebuild (2026-11-28): 3q4/5q4 advance retry, 1q4/7q4 TERMINAL/IO READDIR refusal

**Superseded on 2026-12-05** by the [r29 rebuild](../xz3-20261205-r29/README.md)
(`f4669d5f…`, source `3564a52`) for zq3-r29. zq3-r28 ran this candidate
on 2026-11-30 ([record](../../../../../docs/lab/results/20261130-zq3-r28/README.md)).
The daemon `6d8719af…` passed the f3 observer check, and T1 to T4 passed,
were correlated and released. During T6 a charge on m0's guest ordinary
lane failed at 501 of 512 slots and m0 blocked (R28-1; 8r4, kt4/et4 and
at4 in the guest, jt4 in the daemon). After the guard's stop m1 blocked
with exporter ERROR 2 instead of 5 (R28-5; br4 in the exporter). So r29
rebuilt all three parts. The tooling now refuses this manifest as
superseded, and `FD_ATTR` holds `f4669d5f…` instead.

This candidate supersedes the [r27 rebuild](../xz3-20261128-r27/README.md)
(`63b9060b…`, source `0795549`). zq3-r27 ran it on 2026-11-28
([record](../../../../../docs/lab/results/20261128-zq3-r27/README.md)). The
zp4 daemon `3e7dc2a2…` passed the f3 observer check, and T1's whole guest
probe passed, the inventory `listdir` included. Two findings stopped the
case:
- **R27-1 (tooling):** `correlate.py` refused the case because in-case
  recalls had raised m0's domain fence (1 to 5). 2q4 (merge `6f9dca5`)
  accepts a fence rise only when the completed recalls between the two
  OBSERVEs explain it exactly. `correlate.py` is a lab tool, not package
  content, so the candidate does not change for it; the r28 fill must
  re-pin it.
- **R27-2 (guest):** T1 paid one `EXPECTED_TARGET` recall (5.1 s) because
  an advance refused across a reinstall set `no_advance`, so the retry went
  without advance.

Four tasks changed package content since `0795549`:
- **3q4** (merge `fa75dcb`) and **5q4** (merge `71d82c9`), patch 0004
  (`fs/9p/hfs_mmap.c`): `hfs_mmap_advance_refused` leaves `no_advance`
  clear when the view was reinstalled since the capture, or is no longer
  LIVE (a STOP or fence landed), both read in one `view->lock` section by
  `hfs_mmap_refusal_cause`. Only a refusal on a LIVE view that did not move
  still sets `no_advance`. New guest log lines (rate-limited `pr_info`):
  `advance not adopted (view reinstalled since the capture); releasing that
  lease and acquiring again with advance` and `advance not adopted (view
  left LIVE since the capture); releasing that lease and acquiring again
  with advance`. The unmoved line (`... (view moved or not a candidate);
  releasing that lease and acquiring without advance`) is unchanged.
  `source.json` names the new `hfs_mmap.c` and patch hashes
  (`project_task` 5q4).
- **1q4** (merge `fdf9402`) and **7q4** (merge `884b420`, review `64a9e58`),
  the daemon (`internal/guestbridge/result.go`, `service.go`,
  `internal/controlledvalidation/execution.go`): every READDIR page refusal
  (missing or foreign directory attributes, entry count, order or control
  name, entry object or attribute) is a definite `guestbridge.ResultRefusal`
  with code IO, checked by `checkReaddirPage` on the whole page before any
  grant is issued; `projectPlan` turns it into a failed plan, so the claim
  ends TERMINAL with code IO and QUERY answers the guest an IO error in the
  same CALL. Under the r27 daemon the claim stayed RESERVED at stage
  PREPARING, QUERY answered INDETERMINATE and the guest blocked after its
  30 s deadline (-110). The [linux9p README](../../../linux9p/README.md)
  has the details (1q4, 3q4 and 5q4 sections).

So the guest kernel and the CGO daemon (with the window artifacts) were
rebuilt. Since `0795549`:
- no owned lib9p input changed;
- `go.mod`, `go.sum`, `daemon.py`, `daemon_cgo.py`, `native_guard.py`,
  `kernel.py` and `kernel.config` did not change;
- no Linux patch other than 0004 changed.

So the native exporter is reused byte for byte from `63b9060b` (the r16
method for the native part). It has run since zq3-r21 with `hfs_fdattr`
mounts.

**Build and offline admission only:** nothing ran on f3, Rocky or any VM,
and no SSH was used. Nothing was installed or booted, so `installed`,
`booted` and `native_accepted` stay false, and publication stays null.

| Pin | Value |
|---|---|
| Candidate | `/home/paul/tmp/claude/hfs-xz3-20261128-r28/package` |
| Manifest SHA256 | `86bc0cb7daac4f9af9164f740642d469621046ee65a1f826eee90aee09de6788` (194 files) |
| Source checkout and repository baseline | `64a9e5849072f1df8847744efc286d6c4d6cc900` (main after the 7q4 merge and its review commit). The daemon was rebuilt there, so there is no `inputs/repository-changes.patch` |
| Kernel | `6.1.190-hfs-xz3`: `linux/bzImage` `cc8ad9914f20e4c43b3e8010dfcda6f073c31a4b5fe2ad1c1820fd8320af129f`, `linux/vmlinux` `ef427aba8ccaf9e1cf711b34b07b8cc227aa6db3d256be281616b5b580cae705` (GNU build ID `1817bbb3709dad44ef247f97ff9f7a862e1445da`), `System.map` `dd24f0246e95a4f28b03f432769183c5c4a68b533f3ae283921d4bcced2cf7f2`; `linux/config` `692ed3fa…` and `Module.symvers` `b68cf94aea6ab1f7f8599a1ba229951d4be1b1c4d8272dc4b9ce20f964828f17` byte-identical to `63b9060b` |
| Modules | the five modules are byte-identical to `63b9060b` (same GNU build IDs; `virtio_net` `072995182e1a…`) |
| CGO daemon | `6d8719af4691b573d14659f1604e6aa7ceebe840dcce7823d83b30f4ab7c4699` (from `64a9e58`, go1.27.4, GNU build ID `65e54c8f…`; two forced builds and the window build gave the same bytes; not yet checked on f3) |
| Native exporter | `freebsd/bhyve` `8cadae403dc3f0c7add38f16ec8fae1d00b17c1802f00411896e96fa083aa4d4` (second r21 f3 build, reused) |
| Window test binary / helper | `899753f85d73e1c5a5fc4d3c9e43bd725bff5b03633286cef62ad114f214e18c` / `3b77c39c80d3a34c3ed771253bc44cdba0cf932ed0e305328221d52d3b664514` (from `64a9e58`, rebuilt; helper `llvm-objcopy --strip-debug` `7872b1b4…`, unchanged) |
| G3 init helper | `8c02b98f…`, kept (see "What was reused") |

What the files hold:
- [Evidence](evidence.json): hashes, stage timings, source-suite results,
  receipts and control names.
- [kernel-clean-repro.json](kernel-clean-repro.json): the `compare_kernel.py`
  record (also packaged as `linux/clean-repro.json`), the stage table and
  the ABI negative-control receipt.
- [reused-files.json](reused-files.json): the reused Linux and native files,
  the files that came out identical and the ones that changed.

## Kernel rebuild (r27 method)

- **Source:** a fresh `prepare.py` tree from the cached pinned archive
  `4f3c00db…` (`/home/paul/tmp/claude/c64-config/linux-pinned.tar.gz`;
  nothing downloaded), prepared at `64a9e58`.
- **Two builds at the same O path:** every `kernel.py` stage ran under a
  user systemd scope (two CPUs, 2 GiB, no swap, the r17 40-minute bound).
  The first build tree was moved aside before the repeat. `abi.py collect`
  ran on both packages.
- **Timeouts and resumes (yp4 exercised):** both `vmlinux` stages hit
  `kernel.py`'s 1190 s `make` bound (first 1202 s, repro 1199 s, on a
  loaded host; no load receipt covers the whole of either stage). Each time `kernel.py` returned only
  after the make process group was gone: the driver's settle step found no
  `make` process on the O tree (waited 0 s, both times; `settle.log`), and
  the single resume `r1` on the same O tree finished `vmlinux`
  incrementally (507 s and 380 s), then `image-modules` and `collect`. No
  second resume was needed, and no resume raced an orphaned child (unlike
  r26, before yp4). Stages and receipts: `steps.tsv`,
  `receipts/{first,repro}-*` in the run root.
- **Clean repro:** `compare_kernel.py` found both builds identical (13
  artifacts, the five modules among them, plus the full module ABI).
- **ABI negative controls:** `check_abi_mismatch.py` refused its four
  controls (stock kernel release, different operator config identity,
  missing and different module layout CRC).
- **Against `63b9060b`:** `vmlinux`, `bzImage`, `System.map`, `abi.json`,
  `build.json` and `clean-repro.json` changed; `config`, `Module.symvers`,
  `kernel.release`, `modules.*`, the five modules and `abi-negative.json`
  are byte-identical. No export CRC changed, and no export was added or
  removed. `build.json` records the same recipe hash `a59b6e38…` as r27
  (`kernel.py` is unchanged). SELinux stays an active LSM.

The Linux build trees, the prepared source and the daemon and window Go
build caches were deleted afterwards. The two kernel packages, the daemon
outputs, both window builds (`window-build/run-1`, `run-2`), the candidate
package and every receipt stay in the run root.

## Daemon and window rebuild (r27 method)

- **Daemon:** `daemon.py --prepare` and two forced builds ran from the
  worker worktree at `64a9e58` with no edits. GOMAXPROCS was 2, and the
  private module cache was seeded from the r27 cache, so nothing was
  downloaded. Both builds gave `6d8719af…` (GNU build ID `65e54c8f…`), and
  the builder bindings name this worktree. The Go licence closure equals
  `63b9060b`'s.
- **Window artifacts:** the window test binary is `internal/controlledruntime`
  itself. `GOOS=freebsd go list -test -deps ./internal/controlledruntime`
  lists `internal/guestbridge` and `internal/controlledvalidation` (receipt
  `window-go-list-test-deps.txt`), and 1q4/7q4 changed both. So
  `build-fdescfs-window-artifacts.sh` ran with the explicit commit
  `64a9e58` (recipe `2dbba0e7…`). The two builds were byte-identical, and
  the cross-built daemon equals `6d8719af…`.
  - `fdescfs-namespace.c` and the toolchain are unchanged. The helper
    differs from the `0795549` build only in DWARF, which records the new
    out_dir as comp_dir. With `llvm-objcopy --strip-debug` both are the same
    `7872b1b4…` (receipt `helper-stripped.sha256`).
  - Afterwards only the recipe's default `CANDIDATE` and its header
    comment moved to `64a9e58`.
  - `docs/lab/zq3-fdescfs-window/pins.json` and `build-record.json` name
    the new bytes.

## Guest harnesses

All ran against the fresh tree. The main series ran at nice 10 and started
beside the kernel builds; the retries ran at nice 10 after them, beside
`go test -race`. Results are in `suites.tsv` in the run root:
- with `--sanitize`: `view` and `view --pressure` (the 3q4/5q4 red-first
  and negative cases `retry_advance_refused(HOOK_ADVANCE_REINSTALLED)`,
  `retry_advance_refused_stopped` and `retry_advance_refused_unmoved` are in
  it);
- without it: `capture`, `requests`, and `dirty` (with
  `docs/spec/retained9p-fixtures/views.json`);
- `controlled`: the first run hit `build.py`'s 60 s compile bound
  (`subprocess.TimeoutExpired` on the ASan consumer); the one allowed
  retry passed (110 s);
- `build.py --module-objects` (760 s under load) and `controlled_provider`
  against it, both with the run root as budget root: 73 PASS lines;
- `controlled_received --scenario both` with the worker worktree as host
  tree, so the 1q4/7q4 host code ran. In the combined run (3697 s, beside
  the kernel builds and `go test -race`) 14 of 21 scenarios passed,
  `readdir` among them. Six (`passed-grant`, `advance`, `abandon`,
  `package`, `mixed`, `effected`) failed on `build.py`'s 120 s consumer
  compile bound (`subprocess.TimeoutExpired`), and `provider` failed an
  assertion (below). On the one allowed retry, one scenario after another
  beside `go test -race`, the six passed and `provider` failed again.
  Rows `cr-both`, `cr-retry-*` and `cr-diag-provider` in `suites.tsv`.

**`provider` failed twice, with two different assertions**
(`TestControlledReceivedActualProviderProducer`):
- **Combined run:** `WAIT did not yield after actual backend EAGAIN`
  (`host_test.go.txt:468`). The check is `!nested || c.nativeAgain <=
  before`; the log does not say which half failed. The
  [r26 rebuild](../xz3-20261127-r26/README.md) recorded the same assertion
  (its `evidence.json`, `source_suites.commands`), before 1q4, 3q4, 5q4
  and 7q4.
- **Retry:** three logged misses of the 1 s WAIT window, then `actual
  multipoll EVENT receipt missing after 4 attempts`
  (`host_test.go.txt:431`). No earlier record of this form was found in
  the evidence directories or `docs/lab`.
- **Diagnostic:** one more run passed (rc 0, 52 s). It was not a gate retry.
  It ran without `nice`, beside the `controlledruntime` `-race` follow-up
  run, so it was not alone (load 4.26/7.26/9.51 before it and
  4.35/6.79/9.23 after, 1/5/15 minutes).
- **Why the changed code is unlikely to be involved:** 1q4/7q4 changed
  only the READDIR result refusal path. For 3q4/5q4, `build.py`'s control
  list and source slices put none of the changed advance-refusal functions
  into the consumer. In both retained failing builds those names appear
  only in the copied `hfs_mmap.c`, which the compile command does not name
  and `consumer.c` does not include.
- **Cause:** host load is likely but not established. The combined run's
  `provider` stage ended at 23:19:38 local, with no load receipt during it;
  the nearest is 20.68/26.92/22.39 at 23:14:23
  (`gates/go-test-race.uptime`). The retry series, which ran `provider`
  first, started at 8.36/11.26/16.02 (`cr-retry.uptime`). The comment in
  the private `cr-provider-diag.sh` that gives load 12-30 for both
  failures is not supported by these receipts. This stays an open gap.

Not run: `transport`, `mount_hello`, `setattr`, `codec`, `cursor`,
`policy`, `tag`, `root`, `huge`, `reclaim`, `controlled_crypto` (needs
prepared kernel headers) and `mapped`. 3q4/5q4 changed only the advance
refusal path in `hfs_mmap.c`, which `view --pressure` covers.

## What was reused

- **Native exporter (88 files):** the native FreeBSD files, the three
  source-bundle inputs and the FreeBSD notices, each checked against the
  `63b9060b` manifest.
  - The three native proof records of the second r21 f3 build
    ([records](../xz3-20261125-r21/native-build-records.json)) were copied
    byte for byte from the r21 run root and compared with the collected
    originals. They bind `native_guard.py` `34ddf37c…`, which is unchanged.
  - The 11 packaged owned lib9p inputs equal the repository's.
- **Linux inputs (27 files):** patches 0001-0003 and 0005 with `series`,
  and the 22 Linux and Monocypher notices. All 27 were checked against
  their current source. Patch 0004 comes from the repository.
- **What changed in the manifest (16 files):**
  - the daemon, `freebsd/daemon-build.json`, `daemon-preparation.json` and
    `evidence/daemon-clean-repro.json`;
  - `linux/vmlinux`, `bzImage`, `System.map`, `abi.json`, `build.json` and
    `clean-repro.json`;
  - patch 0004, `inputs/linux-source-manifest.json` (`source.json`) and
    `inputs/linux-source-inventory.json`;
  - `inputs/repository-source.json`, `installation-proposal.json` and the
    packaged copy of `tools/integration/artifacts/README.md`
    (`inputs/admission-recipes/`), which the r27 commit changed.

  Nothing was added or removed; 63 rebuilt or regenerated files came out
  identical (`evidence/actual-builder-bindings.json` among them).
- **Previous candidate:** `63b9060b` still passes `package.py check` and a
  full `admit.py` under the `64a9e58` tooling (receipts `r27-container`,
  `r27-readmit`).
- **G3 init helper:** kept at `8c02b98f…` by the r27 precedent. It is built
  from its own pinned source `e0cca0c` (go1.26.10), not from the candidate
  source, and it is not in the package, so this rebuild does not change
  it. `cmd/homelabfs` at `64a9e58` links `internal/guestbridge`, which
  1q4/7q4 changed, but not `internal/controlledvalidation`
  (`GOOS=linux go list -deps ./cmd/homelabfs`, the same with
  `CGO_ENABLED=0`). The helper is staged only for node-init, volume-init
  and inspect, which encode no guestbridge READDIR result, the only
  guestbridge behaviour 1q4/7q4 changed.

The kernel was prepared, and the daemon and window built, from the worker
worktree at `64a9e58`. The package was assembled there too. The
status receipt shows the tree clean when the daemon builds started. By the
builder's account (no receipt gives the time), pin, test and doc edits began
after both daemon builds, while the kernel and window builds still ran. The
window build exports the commit with `git archive`, and no edit touched
`kernel.py` or another kernel build input. Both window builds, from that
clean export, reproduce the daemon. The edits were set aside as a patch for the assembly,
so `assemble-status` is empty, and applied again afterwards.

## Admission and checks

`assemble.py` sealed and admitted the package. An independent `admit.py` run
against the pinned manifest passed. `check_candidate.py` refused all 26
real-copy mutations for their expected reasons, including the real CGO0
daemon `480713c2…`. The original and the restored copy passed again.

`controller.ADMITTED` and `rocky_kernel.py` now name only this manifest,
and `FD_ATTR` holds it. The offline `admit.py` still accepts older
containers.
- refused as superseded: the r27 `63b9060b…` (R27-2; pre-1q4 daemon), the
  r26 `80cd01bb…` (R26-1), the r25 `a3eac923…` (R25-1), the r24
  `c9500232…` (R24-1), the r23 `21c49a55…` (R23-1), the r22 `2c85b230…`
  (R22-1), the second r21 `f21450ec…` (R21-1) and every earlier candidate;
- still quarantined: `7e962627…`.

`directlaunch/argv.py` and `internal/runtimeprep/testdata/zq3-spec.json`
keep the exporter `8cadae40…`.

**Gates** (on go1.27.4; receipts in `receipts/gates/` in the run root):
- **Python suites passed:** `tools/lab` 249 tests (3 skipped), retained9p
  461 (2q4 added tests), directlaunch 26, artifacts 50.
- **lib9p `verify.sh` and `go vet ./...`:** passed.
- **`golangci-lint run ./...`:** the two staticcheck QF1001 (De Morgan)
  notes already on main (`internal/guestbridge/dispatch.go:226`,
  `internal/journal/segment/cursor.go:147`).
- **`go test -race -p 2 -timeout 60m ./...`:** ran once (private
  `GOCACHE`, 6608 s), alongside both kernel builds and the guest
  suites (1-minute load 20.68 at its start and 9.09 at its end,
  `go-test-race.uptime`). 29 packages passed, and no data race
  was reported. `internal/controlledruntime` hit the 60 min package
  timeout inside `TestZQ3T1CredentialsReplay` (40 min in that test, the
  `advance true, prompt cleanup` subtest running), as in r26; no other
  test in it failed before the timeout.
- **Follow-up runs (the task's rule for that timeout):** `go test -race
  -timeout 60m -skip '^TestZQ3T1CredentialsReplay$'
  ./internal/controlledruntime/` passed (1451 s in the package, 1-minute
  load 9.44 at its start and 2.41 at its end; the 0q4 flake `TestBarrieredTerminalRejectsIncompleteManifest/old-pending-phase`
  passed in it), and `TestZQ3T1CredentialsReplay` alone without `-race`
  passed (248 s; the `advance true` subtests measured 1m06s and 1m04s of
  T1's 4-minute budget, the modelled 22 s held). This rebuild changes no Go
  or C file.

**What the r28 fill must do** (against the
[r27 fill](../../../../../docs/lab/results/20261128-zq3-r27-filled-plan/README.md)):
- **Candidate:** `86bc0cb7daac4f9af9164f740642d469621046ee65a1f826eee90aee09de6788` at
  `/home/paul/tmp/claude/hfs-xz3-20261128-r28/package` everywhere the r27
  fill named `63b9060b…`: the batch template's
  `candidate_manifest_sha256`, the bootstrap plan's
  `fd_attr_candidate_sha256` / `fd_attr_candidate_manifest`, and the
  `controller_batch` and `rocky_kernel_plan` superseded-negative messages
  (they now say "use the r28 rebuild (86bc0cb7…)"; add `63b9060b…` to the
  synthetic superseded checks).
- **Kernel plan:** regenerate the Rocky kernel plan for this manifest
  (`rocky_kernel.py plan`). The kernel values are new: build ID
  `1817bbb3…`, `bzImage` `cc8ad991…`, `vmlinux` `ef427aba…`, `System.map`
  `dd24f024…`. `config` `692ed3fa…`, `Module.symvers` `b68cf94a…`,
  `modules.*` and the five modules keep their r27 values. The bootstrap
  plan's `kernel_plan_sha256` and `fd_attr_kernel_plan`, the staged Rocky
  kernel files and every `vmlinuz`/build-ID check in the sheet follow.
- **Daemon:** `6d8719af…` is new bytes. The zq3-r28 Phase 4 step 1a
  (`--check-process-observer` under the bounded host guard on f3) must
  qualify it before anything else uses it. The fill pins `6d8719af…`
  wherever the r27 fill pinned `3e7dc2a2…`: the bootstrap
  `runtime_sha256`, the candidate file lists (`files_from_manifest`,
  `files_on_disk`), the staged f3 file list, the guard's
  `--runtime-sha256`, `sh/p4-observer.py` and the observer qualification's
  `daemon_sha256`.
- **Window artifacts:** the pins in `docs/lab/zq3-fdescfs-window/pins.json`
  changed (`6d8719af…`, `3b77c39c…`, `899753f8…`). The fill regenerates
  its window pins and window plan from them, and its staged
  `controlledruntime.test` and `fdescfs-namespace` hashes follow.
- **Exporter:** unchanged. `Exporter.SHA256`, the argv record's exporter and
  the staged `bhyve` stay `8cadae40…`.
- **Workstation tools:** `hfs-runtime-prep` and the signer
  `hfs-retained9p-operator` link `internal/guestbridge` and
  `internal/controlledvalidation`, which 1q4/7q4 changed. The fill must
  rebuild both at its own commit with go1.27.4, so the prep and signer
  hashes change.
- **Tool pins:** `controller.py` and `rocky_kernel.py` changed (new
  ADMITTED, FD_ATTR and SUPERSEDED), so their hashes in the fill (the
  bootstrap `kernel_script_sha256`, the staged Rocky `rocky_kernel.py` and
  `workstation_tools`/`lab_tools` included) change. **`correlate.py`
  changed too** (2q4, R27-1): the r27 fill pinned `d20f9753…`; main has
  `8e685ac8d562bda97f328f06e1de9a070d189df46c3e1d51f82cc91ff02e8865`. Re-pin
  it in the fill's `pins.json`, the staged copy and the "Unchanged tools"
  row (move it to the re-pinned row). `guest.py` is unchanged
  (`e436ae72…`, the batch `probe_sha256`), as are `bootstrap.py`,
  `bootstrap_remote.py`, `fill_plan.py`, `pod_fixture.py` and `argv.py`;
  `build-stage.sh` re-hashes every staged copy against main anyway.
- **Paths and run IDs:** run ID `zq3-r28` in every `/var/tmp` path, the
  nmdm device, the VM name and the kernel stage/state directories; the
  private fill under `/home/paul/tmp/claude/hfs-xz3-20261128-r28/zq3-r28-fill`;
  fresh read-only facts (Rocky's incarnation changed at zq3-r27's Phase 12:
  PID 44050, boot `17c39c99…`; the f3 module ids and UEFI vars must be
  re-read), a new argv record and UEFI vars copy, as every fill.
- **Findings, READDIR refusal (1q4/7q4):** replace the r27 sheet's zp4
  refusal text (an open READDIR claim at stage `PREPARING`, QUERY
  INDETERMINATE, a guest `blocked by QUERY timeout on READDIR (-110)` line
  after 30 s, OBSERVE `Open` at 1 or more). With this daemon a host-refused
  READDIR page (missing or foreign directory attributes, or any malformed
  entry) ends its claim **TERMINAL with code IO** in the same CALL: QUERY
  answers the guest `TERMINAL/IO`, the guest's `listdir` fails with an
  error at once, no `-110` block line follows, and `Open` returns to 0 (the
  claim appears as a terminal READDIR with code IO, not as a pending one).
  T1's inventory `listdir` is still expected to pass, so any such refusal,
  and any `malformed READDIR page` (-71) guest line, is a finding.
- **Findings, advance retry (3q4/5q4):** new guest log lines, both
  rate-limited and both expected (they mean the fix ran):
  `observation VIEW_ACQUIRE advance not adopted (view reinstalled since the
  capture); releasing that lease and acquiring again with advance` and
  `observation VIEW_ACQUIRE advance not adopted (view left LIVE since the
  capture); releasing that lease and acquiring again with advance`. The old
  line `... (view moved or not a candidate); releasing that lease and
  acquiring without advance` remains for a refusal on a LIVE, unmoved view.
  R27-2's expectation: T1 should pay no `EXPECTED_TARGET/VIEW_ACQUIRE`
  recall after an advance refused across a reinstall (zq3-r27 had one);
  such a recall right after a reinstalled-advance refusal is R27-2 again.
- **Findings, correlator (2q4):** R27-1 is fixed in the tooling.
  `correlate.py case` accepts a domain fence rise only when the recalls
  that completed between the two OBSERVEs explain it exactly, and needs
  `REOPENED` on both sides for a moved fence; any correlator refusal still
  stops the run as before and is a finding.
- **Approval steps:** booting the kernel, checking SELinux enforcing, and
  mounting through it remain zq3 steps that need explicit approval.
