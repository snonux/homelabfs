# xz3 r27 rebuild (2026-11-28): zp4 READDIR directory attributes

**Superseded on 2026-11-28** by the [r28 rebuild](../xz3-20261128-r28/README.md)
(`86bc0cb7…`, source `64a9e58`) for zq3-r28. zq3-r27 ran this
candidate on 2026-11-28
([record](../../../../../docs/lab/results/20261128-zq3-r27/README.md)).
The zp4 daemon `3e7dc2a2…` passed the f3 observer check, and T1's whole
guest probe passed, the inventory `listdir` included. Then `correlate.py`
refused the case because in-case recalls had raised m0's domain fence
(R27-1, fixed in the tooling by 2q4, outside the package), and T1 paid one
`EXPECTED_TARGET` recall because an advance refused across a reinstall was
not requested again (R27-2). 3q4 and 5q4 fixed R27-2 in guest patch 0004,
and 1q4 and 7q4 made every READDIR page refusal end the claim TERMINAL
with code IO (this candidate leaves it RESERVED at stage PREPARING until
the guest's 30 s QUERY deadline, as described below). So r28 rebuilt the
kernel, the daemon and the window artifacts, and reused this candidate's
exporter `8cadae40…` byte for byte. The tooling now refuses this manifest
as superseded, and `FD_ATTR` holds `86bc0cb7…` instead. This manifest
still passes `package.py check` and `admit.py` under the `64a9e58`
tooling.

This candidate supersedes the [r26 rebuild](../xz3-20261127-r26/README.md)
(`80cd01bb…`, source `9994339`). zq3-r26 ran it on 2026-11-28.
[R26-1](../../../../../docs/lab/results/20261128-zq3-r26/README.md) stopped
T1: hp4 had cleared R25-1, and every probe step and every retention
`lstat` passed. Then the inventory's `os.listdir` of the leaf failed
EACCES. It was the first READDIR through an hfs mount in any zq3 run. m0
logged `blocked by malformed READDIR page on READDIR (-71), exporter ERROR
-`: the host's READDIR Result carried `"attributes": null`, and the guest's
`hfs_iterate` decodes the listed directory's attributes before any entry.

Two tasks merged since `9994339`:
- **zp4** (merge `0795549`, the host fix): `observeView`
  (`internal/fsservice/observation.go`) sets `Result.Attr` to the listed
  directory's attributes from the same cut, and `guestbridge.result`
  (`internal/guestbridge/result.go`) refuses a READDIR outcome without
  them, or with another object's. The guest patches are unchanged. The
  [linux9p README](../../../linux9p/README.md) has the details (zp4
  section).
- **yp4** (merge `b7e849d`): `kernel.py` runs each `make` in its own process
  group and, on timeout, kills and reaps the whole group before the stage
  returns, so a resume can no longer race orphaned children (r26 hit that
  twice). `build.json` records `digest(kernel.py)` as
  `inputs.recipe_sha256`; `assemble.py` and `kernel.py` check it against
  the current recipe, so the r26 kernel package could not be reused as
  recorded.

So the CGO daemon (with the window artifacts) was rebuilt for zp4, and the
guest kernel was rebuilt with the current recipe. Since `9994339`:
- no owned lib9p input changed;
- `go.mod`, `go.sum`, `daemon.py`, `daemon_cgo.py`, `native_guard.py` and
  `kernel.config` did not change;
- no Linux patch and no `source.json` changed.

So the native exporter is reused byte for byte from `80cd01bb` (the r16
method for the native part). It has run since zq3-r21 with `hfs_fdattr`
mounts.

**The kernel image is byte-identical to r26's.** `vmlinux`, `bzImage`,
`System.map`, `config`, `Module.symvers`, `kernel.release`, `modules.*`,
the five modules, `abi.json` and `abi-negative.json` equal `80cd01bb`'s
(GNU build ID `899cc101…`). Only `build.json` (the recipe hash
`a59b6e38…` instead of `0c28913c…`, and the run root in its `O=` and
prefix-map paths; receipt `build-json-r26-diff.txt` in the run root) and
`clean-repro.json` changed. The recipe change does not reach the `make`
output. **The r27 fill must still regenerate the Rocky kernel plan,
because the plan names the manifest, but every kernel and module hash in it
stays the r26 value.**

**Build and offline admission only:** nothing ran on f3, Rocky or any VM,
and no SSH was used. Nothing was installed or booted, so `installed`,
`booted` and `native_accepted` stay false, and publication stays null.

| Pin | Value |
|---|---|
| Candidate | `/home/paul/tmp/claude/hfs-xz3-20261128-r27/package` |
| Manifest SHA256 | `63b9060b0022767ed5ebb340da12348958e91dafcd775fb43107a6bdb28b9128` (194 files) |
| Source checkout and repository baseline | `07955493ca01fbcee01ffbafbb5f0c1fc3723558` (main after the zp4 merge). The daemon was rebuilt there, so there is no `inputs/repository-changes.patch` |
| Kernel | `6.1.190-hfs-xz3`: `linux/bzImage` `8515701f78fe45df94015c3d06009c085db4c9ad604fff6423e8f29e1b229645`, `linux/vmlinux` `cefad6e33d8c10801b07d38b3e6d0d7404d37f515a84a447141ba1b6eda6deb9` (GNU build ID `899cc101b367585991867498ab9601001f528e43`), `linux/config` `692ed3fa…`, `System.map` `d1ec01e8b86ef9fe954494095d866eef7e92e192f6e09e5f9a85c9e17ab12cb0`, `Module.symvers` `b68cf94aea6ab1f7f8599a1ba229951d4be1b1c4d8272dc4b9ce20f964828f17` (all byte-identical to `80cd01bb`) |
| Modules | the five modules are byte-identical to `80cd01bb` (same GNU build IDs; `virtio_net` `072995182e1a…`) |
| CGO daemon | `3e7dc2a2f4844aa55cd264a82a8c84f975c77314cd3f941f422379cd39217583` (from `0795549`, go1.27.4, GNU build ID `43505993…`; two forced builds and the window build gave the same bytes; not yet checked on f3) |
| Native exporter | `freebsd/bhyve` `8cadae403dc3f0c7add38f16ec8fae1d00b17c1802f00411896e96fa083aa4d4` (second r21 f3 build, reused) |
| Window test binary / helper | `0ca744a0585827e98b274f03f5ceaec767d66831da676be1a23354477ec147bc` / `972428f0db232652543e8e2b6fbfe02271cccf981e47211d504d6eadde3e8fcb` (from `0795549`, rebuilt; helper `llvm-objcopy --strip-debug` `7872b1b4…`, unchanged) |

What the files hold:
- [Evidence](evidence.json): hashes, stage timings, source-suite results,
  receipts and control names.
- [kernel-clean-repro.json](kernel-clean-repro.json): the `compare_kernel.py`
  record (also packaged as `linux/clean-repro.json`), the stage table and
  the ABI negative-control receipt.
- [reused-files.json](reused-files.json): the reused Linux and native files,
  the files that came out identical and the 12 that changed.

## Kernel rebuild (r26 method)

- **Source:** a fresh `prepare.py` tree from the cached pinned archive
  `4f3c00db…` (`/home/paul/tmp/claude/c64-config/linux-pinned.tar.gz`;
  nothing downloaded), prepared at `0795549`.
- **Two builds at the same O path:** every `kernel.py` stage ran under a
  user systemd scope (two CPUs, 2 GiB, no swap, the r17 40-minute bound).
  The first build tree was moved aside before the repeat. `abi.py collect`
  ran on both packages.
- **Timeouts and resumes: none.** Both `vmlinux` stages finished inside
  `kernel.py`'s 1190 s `make` bound (first 728 s at host load about 5-7,
  repro 991 s at load 7-16, alongside `go test -race` and
  `controlled_received`). No stage was resumed. So this run did **not**
  exercise yp4's process-group timeout path on the real kernel; only yp4's
  unit tests cover it. The driver's settle step, kept as a check, found no
  `make` process on the O tree before the repeat build (waited 0 s,
  `settle.log` in the run root).
- **Clean repro:** `compare_kernel.py` found both builds identical (13
  artifacts, the five modules among them, plus the full module ABI).
- **ABI negative controls:** `check_abi_mismatch.py` refused its four
  controls (stock kernel release, different operator config identity,
  missing and different module layout CRC).
- **Against `80cd01bb`:** every file of the kernel package but
  `build.json` is byte-identical (above), although the run root, and so
  the `O=` path, differs from r26's: the recipe maps both paths away with
  `-fdebug-prefix-map`/`-fmacro-prefix-map`. No export CRC changed, and no
  export was added or removed. SELinux stays an active LSM.

The Linux build trees, the prepared source and the daemon and window Go
build caches were deleted afterwards. The two kernel packages, the daemon
outputs, both window builds (`window-build/run-1`, `run-2`), the candidate
package and every receipt stay in the run root.

## Daemon and window rebuild (r26 method)

- **Daemon:** `daemon.py --prepare` and two forced builds ran from the
  worker worktree at `0795549` with no edits. GOMAXPROCS was 2, and the
  private module cache was seeded from the r26 cache, so nothing was
  downloaded. Both builds gave `3e7dc2a2…` (GNU build ID `43505993…`), and
  the builder bindings name this worktree. The Go licence closure equals
  `80cd01bb`'s.
- **Window artifacts:** the window test binary is `internal/controlledruntime`
  itself. `GOOS=freebsd go list -test -deps ./internal/controlledruntime`
  lists `internal/fsservice` and `internal/guestbridge` (receipt
  `window-go-list-test-deps.txt`), and zp4 changed both. So
  `build-fdescfs-window-artifacts.sh` ran with the explicit commit
  `0795549` (recipe `e135caa3…`). The two builds were byte-identical, and
  the cross-built daemon equals `3e7dc2a2…`.
  - `fdescfs-namespace.c` and the toolchain are unchanged. The helper
    differs from the `9994339` build only in DWARF, which records the new
    out_dir as comp_dir. With `llvm-objcopy --strip-debug` both are the same
    `7872b1b4…` (receipt `helper-stripped.sha256`).
  - Afterwards only the recipe's default `CANDIDATE` and its header
    comment moved to `0795549`.
  - `docs/lab/zq3-fdescfs-window/pins.json` and `build-record.json` name
    the new bytes.

## Guest harnesses

All ran against the fresh tree, alongside the kernel builds, at nice 10.
Results are in `suites.tsv` in the run root:
- with `--sanitize`: `view` and `view --pressure`;
- without it: `capture`, `requests`, and `dirty` (with
  `docs/spec/retained9p-fixtures/views.json`);
- `controlled` (63 s; `build.py`'s 60 s compile bound held, no retry was
  needed);
- `build.py --module-objects` (85 s) and `controlled_provider` against it,
  both with the run root as budget root: 73 PASS lines;
- `controlled_received --scenario both` with the worker worktree as host
  tree, so the zp4 host code ran: all 21 scenarios passed in the combined
  run (2127 s, host load up to 17 alongside the repro kernel build and
  `go test -race`); no retry was needed.

Every suite passed on the first run.

Not run: `transport`, `mount_hello`, `setattr`, `codec`, `cursor`,
`policy`, `tag`, `root`, `huge`, `reclaim`, `controlled_crypto` (needs
prepared kernel headers) and `mapped`. The guest patches did not change
since r26, where all but the last two passed.

## What was reused

- **Native exporter (88 files):** the native FreeBSD files, the three
  source-bundle inputs and the FreeBSD notices, each checked against the
  `80cd01bb` manifest.
  - The three native proof records of the second r21 f3 build
    ([records](../xz3-20261125-r21/native-build-records.json)) were copied
    byte for byte from the r21 run root and compared with the collected
    originals. They bind `native_guard.py` `34ddf37c…`, which is unchanged.
  - The 11 packaged owned lib9p inputs equal the repository's.
- **Linux inputs (28 files):** all five patches with `series`, and the 22
  Linux and Monocypher notices. All 28 were checked against their current
  source.
- **What changed in the manifest (12 files):**
  - the daemon, `freebsd/daemon-build.json`, `daemon-preparation.json`,
    `evidence/daemon-clean-repro.json` and
    `evidence/actual-builder-bindings.json`;
  - `linux/build.json` and `linux/clean-repro.json`;
  - `inputs/repository-source.json` and `installation-proposal.json`;
  - the packaged copies of `kernel.py`, `test_artifacts.py` and
    `tools/integration/artifacts/README.md`
    (`inputs/admission-recipes/`), which yp4 changed.

  Nothing was added or removed.
- **Previous candidate:** `80cd01bb` still passes `package.py check` and a
  full `admit.py` under the `0795549` tooling (receipts `r26-container`,
  `r26-readmit`). That is expected despite yp4: a sealed container is
  checked against its own packaged recipes. Only reassembling a package
  around the r26 kernel package fails, because `assemble.py` compares the
  current `kernel.py` digest with the kernel's recorded `recipe_sha256`.
- **G3 init helper:** kept at `8c02b98f…`. It is not in the package.
  `cmd/homelabfs` links `internal/fsservice` (and so `internal/guestbridge`)
  through `internal/daemoncli`, but the helper is staged only for
  node-init, volume-init and inspect, which serve no READDIR observation
  and encode no guestbridge READDIR result, the only behaviour zp4
  changed.

The kernel was prepared, and the daemon and window built, from the worker
worktree at `0795549`. The package was assembled there too. There were no
edits during the builds or the assembly, and `assemble-status` is empty.
The pin and doc edits came afterwards.

## Admission and checks

`assemble.py` sealed and admitted the package. An independent `admit.py` run
against the pinned manifest passed. `check_candidate.py` refused all 26
real-copy mutations for their expected reasons, including the real CGO0
daemon `480713c2…`. The original and the restored copy passed again.

`controller.ADMITTED` and `rocky_kernel.py` now name only this manifest,
and `FD_ATTR` holds it. The offline `admit.py` still accepts older
containers.
- refused as superseded: the r26 `80cd01bb…` (R26-1), the r25 `a3eac923…`
  (R25-1), the r24 `c9500232…` (R24-1), the r23 `21c49a55…` (R23-1), the
  r22 `2c85b230…` (R22-1), the second r21 `f21450ec…` (R21-1) and every
  earlier candidate;
- still quarantined: `7e962627…`.

`directlaunch/argv.py` and `internal/runtimeprep/testdata/zq3-spec.json`
keep the exporter `8cadae40…`.

**Gates** (on go1.27.4; receipts in `receipts/gates/` in the run root):
- **Python suites passed:** `tools/lab` 249 tests (3 skipped), retained9p
  445, directlaunch 26, artifacts 50 (yp4 added six).
- **lib9p `verify.sh` and `go vet ./...`:** passed.
- **`golangci-lint run ./...`:** the two staticcheck QF1001 (De Morgan)
  notes already on main (`internal/guestbridge/dispatch.go:226`,
  `internal/journal/segment/cursor.go:147`).
- **`go test -race -p 2 -timeout 60m ./...`:** ran once (private
  `GOCACHE`, 3951 s), alongside the repro kernel build and
  `controlled_received` at host load up to 17. 29 packages passed, and no
  data race was reported. `internal/controlledruntime` finished all its
  tests in 2326 s, `TestZQ3T1CredentialsReplay` included (no package
  timeout this time), but one subtest failed:
  `TestBarrieredTerminalRejectsIncompleteManifest/old-pending-phase`
  (`restart_test.go:1035: EOF`). The C restart child had aborted on
  `restart_child.c:214`, `hfs9p_add_session_tuple(...)` failing while it
  rebuilt the owner (retained under
  `/home/paul/tmp/claude/restart-3160870020` and
  `/home/paul/tmp/claude/hfs-c6-2633779358`). It ran at 13:19 UTC, at the
  load peak.
- **Follow-up runs:** that test alone passed 3 times without `-race` and 5
  times with `-race` (a targeted diagnostic run, not a second suite run).
  This rebuild changes no Go file and no C file, so the failure is a
  load-dependent flake of the restart fixture, not a candidate defect; it
  is recorded as a gap. `TestZQ3T1CredentialsReplay` alone without
  `-race` passed (283 s; the `advance true` subtests measured 1m04s and
  1m16s of T1's 4-minute budget, the modelled 22 s held).

**What the r27 fill must do** (against the
[r26 fill](../../../../../docs/lab/results/20261128-zq3-r26-filled-plan/README.md)):
- **Candidate:** `63b9060b0022767ed5ebb340da12348958e91dafcd775fb43107a6bdb28b9128` at
  `/home/paul/tmp/claude/hfs-xz3-20261128-r27/package` everywhere the r26
  fill named `80cd01bb…`: the batch template's
  `candidate_manifest_sha256`, the bootstrap plan's
  `fd_attr_candidate_sha256` / `fd_attr_candidate_manifest`, and the
  `controller_batch` and `rocky_kernel_plan` superseded-negative messages
  (they now say "use the r27 rebuild (63b9060b…)"; add `80cd01bb…` to the
  synthetic superseded checks).
- **Kernel plan:** regenerate the Rocky kernel plan for this manifest
  (`rocky_kernel.py plan`), because the plan names the manifest and the
  package path. Its kernel and module values stay the r26 ones: build ID
  `899cc101…`, `bzImage` `8515701f…`, `vmlinux` `cefad6e3…`, `System.map`
  `d1ec01e8…`, `config`, `Module.symvers`, `modules.*` and the five
  modules. The bootstrap plan's `kernel_plan_sha256` and
  `fd_attr_kernel_plan` follow the new plan.
- **Daemon:** `3e7dc2a2…` is new bytes. The zq3-r27 Phase 4 step 1a
  (`--check-process-observer` under the bounded host guard on f3) must
  qualify it before anything else uses it. The fill pins `3e7dc2a2…`
  wherever the r26 fill pinned `024528a4…`: the bootstrap
  `runtime_sha256`, the candidate file lists (`files_from_manifest`,
  `files_on_disk`), the staged f3 file list, the guard's
  `--runtime-sha256`, `sh/p4-observer.py` and the observer qualification's
  `daemon_sha256`.
- **Window artifacts:** the pins in `docs/lab/zq3-fdescfs-window/pins.json`
  changed (`3e7dc2a2…`, `972428f0…`, `0ca744a0…`). The fill regenerates
  its window pins and window plan from them, and its staged
  `controlledruntime.test` and `fdescfs-namespace` hashes follow.
- **Exporter:** unchanged. `Exporter.SHA256`, the argv record's exporter and
  the staged `bhyve` stay `8cadae40…`.
- **Workstation tools:** `hfs-runtime-prep` and the signer
  `hfs-retained9p-operator` link `internal/fsservice` and
  `internal/guestbridge`, which zp4 changed. The fill must rebuild both at
  its own commit with go1.27.4, so the prep and signer hashes change.
- **Tool pins:** `controller.py` and `rocky_kernel.py` changed (new
  ADMITTED, FD_ATTR and SUPERSEDED), so their hashes in the fill (the
  bootstrap `kernel_script_sha256`, the staged Rocky `rocky_kernel.py` and
  `workstation_tools/lab_tools` included) change. `guest.py` is unchanged
  since the r26 fill (`e436ae72…`, the batch `probe_sha256`).
- **Paths and run IDs:** run ID `zq3-r27` in every `/var/tmp` path, the
  nmdm device, the VM name and the kernel stage/state directories; the
  private fill under `/home/paul/tmp/claude/hfs-xz3-20261128-r27/zq3-r27-fill`;
  fresh read-only facts (Rocky's incarnation changed at zq3-r26's Phase 12:
  PID 98423, boot `38450180…`; the f3 module ids and UEFI vars must be
  re-read), a new argv record and UEFI vars copy, as every fill.
- **Findings:** the guest log lines are unchanged (no guest patch changed),
  so the r26 sheet's T1 rules carry over. New for zp4: T1's retention
  inventory `listdir` is now expected to pass; any `malformed READDIR page`
  guest line is a finding (R26-1 again), and so is a host READDIR reply
  refused with IO by `guestbridge.result`. That refusal does not answer an
  error: the claim stays RESERVED at stage PREPARING, QUERY answers
  INDETERMINATE, and after its 30 s deadline the guest logs `blocked by QUERY
  timeout on READDIR (-110)` (never a `-71`); the OBSERVE claim summary keeps
  `Open` at 1 or more (corrected after the zq3-r27 fill review). That is
  the behaviour of this r27 candidate only: task `1q4` (after r27) protects
  the refusal as a TERMINAL failed READDIR result with code IO, so QUERY
  answers the guest an IO error, the guest's `listdir` fails without a
  -110 block, and `Open` returns to 0. A later candidate needs the daemon
  and window rebuilt, and its fill must describe the refusal that way (see
  the [linux9p README](../../../linux9p/README.md) zp4 section).
- **Approval steps:** booting the kernel, checking SELinux enforcing, and
  mounting through it remain zq3 steps that need explicit approval.
