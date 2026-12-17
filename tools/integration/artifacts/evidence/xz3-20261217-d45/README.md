# xz3 d45 rebuild (2026-12-17): the d45 diagnostic candidate 88f79061

**Candidate manifest
`88f79061489ab26150d1bc2c96dbd6457d11b974a66407046a49884efa900a0d`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261217-d45/package`
(task j45). Source checkout and repository baseline: **main
`80288f3739257c6f82ab72f7f080e63971a4a3d9`** (the g45 merge), with no
`inputs/repository-changes.patch` and no unmerged branch. Previous
candidate: r39 [`9cd7f951`](../xz3-20261216-r39/README.md), which zq3-r39
and zq3-r40 ran ([r40 record](../../../../../docs/lab/results/20261216-zq3-r40/README.md):
the whole planned matrix, T5 deferred).

This is the candidate the
[d45 recall timing plan](../../../../../docs/lab/D45-recall-timing-plan.md)
asks for: the first one with c45 and f45. **All three parts have new
bytes** (the r29 method): the guest kernel was rebuilt from a fresh
prepared tree, the native exporter was rebuilt on f3, and the CGO daemon
and, outside the package, the window artifacts were rebuilt. **Build and
offline admission only, plus the guarded exporter build and lib9p
native-verify on f3.** Nothing was installed, booted or run on a VM;
Rocky was only asked `rpm -q glibc golang` and `needs-restarting -r`.

| Part | sha256 | Since r39 `9cd7f951` |
|---|---|---|
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `cccb06d5482ee35f6f62a44488afd3bcd732d3f72f1a3b02989e74cb586d58db` | f45's patches 0004 and 0005 (r38/r39: `067fae10…`) |
| `linux/vmlinux` (GNU build ID `eb36cc33ceeb1a039a542f72dba52b846b64a442`) | `db4bf45f99537502235446fc4a58f971201dec276fc1e856596c04009fa97e81` | r38/r39 build ID `04b09fb2…` |
| `linux/System.map` | `623f44943513d6958779f1e1acfd42a6a8ec1f73f002b36e3ac83ed35ab62129` | changed |
| `linux/Module.symvers` | `ca52e452101faa4382e514ccba1f994cf1841f07b3e68a2e4499bd78e15a4e2d` | 7,394 exports, none added or removed; 12 CRCs changed |
| `linux/config` | `799539e5867beee8c9b088339f53f1d7802fcbd7d876fcc213f6dbd1c622e6f4` | the same. All five modules are byte-identical to r38's (`virtio_net` build ID `4d306080…`), and so are `modules.order`, `modules.builtin`, `modules.builtin.modinfo` and `kernel.release` |
| Native exporter `freebsd/bhyve` (GNU build ID `886a8d0a0d91bc2e2e044c65d457c8e500712489`, 817,040 bytes) | `05d7336440de3c6d7141c7f325243127d03ffdeccc32b61c7a975bd877c0255e` | f45's `forwarder/timing` (r29 to r39: `4be8a0b9…`) |
| `freebsd/lib9p.a` / `lib9p_pie.a` | `d6923808…` / `5cf6d6c0…` | changed (r29: `112974b2…` / `881f91f5…`) |
| `libvmmapi.a`, `libvmmapi_pie.a`, `bhyve-slirp-helper` | `47ea581b…`, `4cd317ab…`, `15eb3296…` | the same |
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `0a56dc6757b929e555dd63af089ece5772dbc95f`, 12,385,824 bytes) | `6a367461147c79ac832e5bf5f5ab76c651605329ed63b824117998aaa5421e8c` | rebuilt twice from `80288f37` (r39: `597d6ad7…`) |
| Window test `controlledruntime.test` (16,198,960 bytes) | `2fed210b4b8c402ffd52fda11cfbaedf4bed45f9ae6134827a8dc00d12e86b0d` | rebuilt (r39 `a6d29576…`) |
| Window helper `fdescfs-namespace` | `504de12e86eb6716ee758b91ee0077eb76872e812e6ab809993221739eb16d71` | DWARF only. Stripped, it is `7872b1b4…`, the same as r39's |

## What is in this candidate (decided by the task, recorded here)

- **c45:** the retained cut store, `LedgerSchema` 4 and OBSERVE's
  `controller.recall_timings` section (daemon).
- **f45:** the exporter's `forwarder/timing` file (`hfs9p.c`, `hfs9p.h`,
  `hfs9p_ledger.c`/`.h`, `hfs9p_supervisor.c`) and the guest's
  `/sys/kernel/homelabfs/recall_timing_v1` with its records (patches 0004
  and 0005).
- **g45:** the per-op State hashing cut (daemon, `internal/viewcontrol`).
- **6z4, accepted deliberately.** Its off-by-default normalnode R20 wiring
  is on main at `80288f37`, and the daemon links it. The task's default
  (observer suggestion, adopted on task j45): 6z4's review confirmed the
  default path is unchanged, and leaving it out would need a separate,
  untested branch. This departs from the letter of
  [Direction.md](../../../../../docs/Direction.md) item 3 ("the pinned zq3
  and d45 candidates must not pick this work up"); the safety condition
  behind it, an unchanged default path, is what the tests below check.
  - `GOOS=freebsd go list -deps ./cmd/hfs-controlled-runtime` lists
    `internal/normalnode`, so **the daemon links normalnode**. The set of
    linked packages is the same 30 as r39's.
  - 6z4's default-path tests ran on this exact commit (clean worktree at
    `80288f37`, 6G scope): `go test -v -count=1 ./internal/normalnode/
    ./internal/replication/sequencer/ ./internal/daemoncli/` exited 0 (177
    top-level tests passed, 5 skipped: the Linux CLI and helper
    integration tests that need FUSE or root, none of them 6z4's). Among
    them: from 6z4's merge `eae50728`, `TestPublishWaitsForReadsAndRecordsFirst`,
    `TestFailedPublishLeavesNoRecord`,
    `TestPublishKeepsEarlierRecordAndRefusesConflict`
    (`publishing_view_test.go`) and `TestR20AcceptanceThroughRealWiring`;
    and the default/off tests of the packages the daemon links:
    `TestDefaultStartBuildsNoReplicationService`,
    `TestDefaultStartBuildsNoRoleState`,
    `TestEnabledStartWithoutAuthorityStaysUnready`,
    `TestDefaultDaemonBuildsNoReplicationService`,
    `TestReplicationServeOffByDefault` and
    `TestR10FirstCutIsLinkedOnlyBehindOffByDefaultConfig`.
- **Out:** 7z4, 8z4 and zz4 are not on main at `80288f37`.
- The zq3 spec does not turn the R10/R11/R20 wiring on.

## What changed in package content since `1a9c605b`

- **Guest kernel inputs.** `git diff 43fbbcf5 80288f37` (r38's kernel
  source) over the patches, `series`, `source.json`, `prepare.py`,
  `kernel.config`, `kernel.py` and the kernel recipes changes only:
  - `0004-hfs1-physical-views.patch` (f45: the recall timing records in
    `hfs_mmap.c`, `hfs_view.c` and `hfs_view.h`; 317,297 → 327,266 bytes);
  - `0005-hfs1-controlled-guest-provider.patch` (f45: the
    `recall_timing_v1` kernfs file in `hfs_controlled_artifacts.c`,
    created 0400 root beside `admission_v1`; a failed create is ignored);
  - `source.json` (the two patch digests and the four patched-file
    digests).

  `kernel.config` and `kernel.py` did not change, so the config is r38's.
- **Native exporter inputs.** The owned lib9p inputs that differ from r39's
  package are `src/hfs9p.c`, `src/hfs9p.h`, `src/hfs9p_ledger.c`,
  `src/hfs9p_ledger.h` and `src/hfs9p_supervisor.c` (f45). The other six
  owned inputs and every native recipe (`native_guard.py` `e8d1b04e…`,
  `native_build.py`, `native_source.py`, `native_bundle.py`, `elf.py`,
  `runner_process.py`) are unchanged since r29.
- **Daemon.** `git diff --name-only 1a9c605b 80288f37`, limited to the
  package directories in the daemon's `GOOS=freebsd go list -deps` and
  with tests excluded, gives 30 Go files from three merges: c45
  (`d4bb73b2`, 21 files in `internal/controlledruntime`,
  `internal/guestbridge` and `internal/viewcontrol`), g45 (`80288f37`, 9
  files in `internal/viewcontrol`, some also c45's) and 6z4 (`eae50728`:
  `internal/normalnode/{closure,published,publishing_view}.go` and
  `internal/replication/sequencer/reads.go`). f45 changed no Go file.
  `go.mod` and `go.sum` did not change.
- Against `9cd7f951` the manifest changed in 31 files; none was added or
  removed: the 21 rebuilt files in `reuse.json`'s `rebuilt_changed`, the
  five owned lib9p inputs, `evidence/daemon-clean-repro.json`,
  `evidence/native-clean-repro.json`, `inputs/repository-source.json`,
  `installation-proposal.json` and `inputs/admission-recipes/README.md`.
- The probe `internal/controlledruntime/probe/installed.py` did not change,
  so `observer_key.py`'s `PROBE_SHA256` pin stays.

## Guest kernel

- `prepare.py` started a fresh tree from the cached pinned archive
  (`/home/paul/tmp/claude/linux-pinned.tar.gz`, `4f3c00db…`). Then came two
  `kernel.py` builds at the same O path, each under a 4G user scope with
  `-j2`, from the clean worktree at `80288f37`; the first tree was moved
  aside before the repeat. No stage hit a bound; `vmlinux` took 477 s and
  488 s.
- `compare_kernel.py`: "actual clean full kernel, bzImage, all
  modules/config/symvers and ABI byte-identical; unbooted"
  ([kernel-clean-repro.json](kernel-clean-repro.json), which equals the
  packaged `linux/clean-repro.json`). `abi.py collect` returned rc 0 on
  both packages, and `check_abi_mismatch.py` refused its controls.
- **`compare_kernel.py` against r38's first package refused, as
  expected,** with "different source/config/compiler/recipe/environment
  inputs". [kernel-vs-r38.json](kernel-vs-r38.json) lists the difference:
  the inputs differ in the source inventory and maintained-source manifest
  digests (f45's patches) and in the run-root paths inside `KCFLAGS`'
  prefix maps and `make`'s `O=` (both mapped away in the output). The
  artifacts that changed are `bzImage`, `vmlinux`, `System.map` and
  `Module.symvers`; the config, the five modules and the other module
  records are byte-identical to r38's.
- Config facts are r38's: `CONFIG_BPF_SYSCALL`, `CONFIG_CGROUP_BPF` and
  `CONFIG_CGROUP_DEVICE` set, `CONFIG_SWAP` and `CONFIG_KPROBES` unset.

## Native exporter (r21/r29 method, on f3)

The records are in [native-build-records.json](native-build-records.json).

- **Root** `/var/tmp/hfs-xz3-20261217-d45-r1` on f3 (left in place), with
  pinned-key SSH only (`docs/lab/f3-host-known_hosts`, as the earlier
  records). No privilege, install, mount or VM action. Every stage ran
  under `native_guard.py` `e8d1b04e…` (1 CPU, 512 MiB, 20 minutes per
  stage, 3.5 GiB memory floor), pinned to Rocky PID 60974, started
  `Wed Dec 16 20:03:06 2026` UTC, `rocky.conf` `c101adf1…` (memory 12G).
  The f3 facts before and after were the same, and `/dev/vmm` held only
  `rocky`. The guard refused nothing (`memory_refusal` null in every
  stage). A first read of the facts through the csh login shell failed on
  a `for` loop and is kept beside them; the facts were then read with
  `/bin/sh -s`.
- **Results.**
  - The two clean builds (140 s and 131 s) were equal in all 83 files.
  - Source inventory `60243338…`, bundle `eb8abfbe…`, 8,670 source files.
  - **lib9p `native-verify.sh` passed under the guard (rc 0, 18.7 s in
    the guard, 20 s wall)**, with `fixtures.h` `679eba06…`, the same as the
    r29 build's.
  - `collect-native.py` collected the package read-only (88 files).
- **Owned inputs.** `stage-package.py` checked that the repository's 11
  owned lib9p inputs equal the seed staged on f3 (`native-stage-files.json`).
- D45 plan section 6, check 3 ("native-verify and the bhyve build pass
  before the candidate is pinned") is met, so the candidate carries f45's
  exporter.

## CGO daemon and window artifacts

- **Toolchain.** clang, `ld.lld`, go1.27.4 and `freebsd-cc` are unchanged
  since r39 (`toolchain.sha256` equal); the sysroot capture is still
  `c16fdc1c…`. The module cache was seeded from r39's; nothing was
  downloaded.
- **Daemon (`daemon.py`).** `--prepare` and two forced builds from the
  clean worktree at `80288f37` (2, 21 and 23 s, in 6G scopes) gave the same
  bytes (`6a367461…`).
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from `80288f37`,
  recipe `81b077fb…`, before its default moved).** Two runs gave the same
  bytes, the cross-built daemon is `6a367461…`, and the recipe ended with
  exit 0.

## Assembly and controls

- `stage-package.py` (the r29 method, with r39 `9cd7f951` as the previous
  candidate) and [reuse.json](reuse.json):
  - 26 Linux inputs were reused byte for byte, each checked against its
    current source: patches 0001-0003 with `series`, and the notices;
  - the 88 collected native files were added; 81 are identical to r39's;
  - of the rebuilt files, 96 are byte-identical to r39's and 21 changed.
- `assemble.py` admitted `88f79061…`, and the independent `admit.py`
  passed (`container_verified`, `full_components_verified`, not booted or
  installed).
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `80288f37` (`f39142fe…`, go1.27.4,
  `-trimpath`).

## Guest suites

Each suite ran in a 6G user scope under the shared harness lock, on this
run's fresh prepared tree.

- From the clean worktree at `80288f37`: `view`, `view-pressure`,
  `capture`, `requests`, `dirty`, `object-check` and `controlled-provider`
  exited 0 (4, 5, 4, 2, 3, 45 and 18 s), each on its first run.
- **`controlled` FAILED (exit 1, 11 s) on main `80288f37`: the harness
  does not compile.** f45 added an eighth field, `protect_timing_cb`, to
  `Hfs9pVerifier` (`hfs9p.h`) and updated the lib9p tests, but not the
  linux9p harness consumers. `tests/controlled/consumer.c:700` initializes
  it with seven values, and the harness compiles with `-Wextra -Werror`:
  `error: missing initializer for field 'protect_timing_cb' of
  'Hfs9pVerifier' [-Werror=missing-field-initializers]`.
  `tests/controlled_received/consumer.c` (two places, same flags) and
  `tests/mapped/consumer.c` have the same seven-value initializer. Not a
  candidate defect: no harness consumer is package content, and the
  exporter's own tests (native-verify on f3) pass. The output is kept
  under `suites/controlled/` in the run root. j45 fixes the harness
  (section "Harness fix" below).
- **Diagnostic only, not a qualification:** from `diag-src/`, a detached
  worktree at `80288f37` with exactly that `NULL` added in the three
  consumers (`receipts/diag-harness.patch`, uncommitted), `controlled`
  passed (rc 0, 29 s; every Go test in its stages passed).
  `controlled_received --scenario both` from the same diagnostic copy
  **failed (rc 1, 378 s): all 33 scenarios failed at their first build
  step**, the userspace compile of the patched guest sources. f45's new
  kernel code is not covered by this harness's userspace build:
  `hfs_view.c:981` calls `ktime_get_ns`, and `control.inc` calls
  `ktime_get_real_ns`, `hfs_mmap_timing_start`, `hfs_mmap_timing_attempt`
  and `hfs_mmap_timing_done`, all "implicit declaration" errors under
  `-Werror` (f45 added the matching stubs to `tests/view/compat.h` and
  `tests/pressure/compat_extra.h`, not to `controlled_received`). It ran
  once, detached, under the c35 start rule (readings 1.18 and 0.52 at
  06:35:53Z and 06:36:53Z, 27.0 GB available, no other `go test`; load
  2.18 at its end, 06:43:11Z). Its outputs are under `suites/cr-both-diag/`
  and the retained failed C6 fixtures under `/tmp/hfs04kernel-kzpexsot/`.
- So **`controlled_received --scenario both` cannot run on main
  `80288f37`**, and it was not run on the clean commit: its consumer has
  the same seven-value initializer and the same flags, and its userspace
  build lacks f45's declarations. The kernel itself built with these calls
  in both builds, and `object-check` and `controlled-provider` (which
  compile the real `fs/9p` objects, controlled included) passed.

## Harness fix (j45, its own commit) and the qualifying runs

The orchestrator asked j45 to fix both harnesses itself (test files only)
and to run them against the candidate's sources. **Red** is the two
failures above, plus the new hermetic check
`tools/integration/linux9p/test_harness_compat.py`, which fails nine
subtests on the `80288f37` harness files (`receipts/harness-compat-red.log`:
the four positional `Hfs9pVerifier` initializers, the four clock names
`controlled_received/compat.h` lacks, and the timing helpers outside the
block `build.py` copies) and passes on the fix.

The fix (`receipts/harness-fix.patch`, sha256 `c89b92f6…`):
- `NULL` as the eighth value of the `Hfs9pVerifier` initializers in
  `tests/controlled/consumer.c`, `tests/controlled_received/consumer.c`
  (two) and `tests/mapped/consumer.c`;
- `tests/controlled_received/compat.h` defines `ktime_get_ns` and
  `ktime_get_real_ns` (real clocks, as `tests/view/compat.h` does since
  f45), `NSEC_PER_USEC` and `div_u64`;
- `tests/controlled_received/build.py` copies `hfs_mmap.c`'s f45 timing
  block (its comment up to `hfs_timing_show_histogram`: the ring,
  histograms, lock and the `hfs_mmap_timing_*` helpers) into
  `control.inc`;
- the `../linux9p/tests/controlled/consumer.c` pin in
  `lib9p/owned-inputs.json` moves to `f9add90b…`.

**The candidate stays `88f79061…`** (`receipts/harness-fix-not-package.txt`):
no `manifest.json` path is under `linux9p/tests` (the two matches of the
check's file-name test are the `native_build.py` recipes), the package was
assembled from `80288f37` with no `inputs/repository-changes.patch`, and
nothing was reassembled. `lib9p/owned-inputs.json` is one of the files
`assemble.py` diffs against the baseline, so a later reassembly from a
commit with this fix would carry that one repin as a repository change,
as r38's `et4_test.inc` and xx4's repins did; the exporter is built from
the owned sources, not from this pin file. The guest sources, the lib9p
sources and every recipe are untouched.

Runs, each from `fix-src/` (a detached worktree at `80288f37` with only
that patch applied), on the candidate's own prepared tree
(`linux-source`, the tree the kernel was built from), in a 6G scope under
the harness lock:
- `controlled`: **passed** (rc 0, 32 s, `suites-fix/controlled-fixsrc`;
  an earlier run from the j45 worktree also passed, 28 s);
- `controlled_received --scenario both`: **passed, rc 0, 3,879 s, all 33
  scenario stages `ok`, 65 named Go tests PASS, none failed**
  (`suites/cr-both-fix/`). One run, launched detached under the c35 start
  rule (readings 2.37 and 0.90 at 07:17:40Z and 07:18:40Z, 27.0 GB
  available; load 1.82 at its end, 08:23:19Z). The foreground re-run of
  the four `tools/lab` SIGINT modules (below) overlapped its first 35 s.
  It found no defect in f45's guest or receive code: every scenario's
  consumer now compiles the real `hfs_mmap.c` executor and drained-work
  functions with f45's timing calls in them.

**Prevention.** `docs/Test-automation.md` and the linux9p README now say
to run `test_harness_compat.py` and then the harness sweep (`sweep.py`,
which builds every harness) after any change to the guest patches (0004,
0005) or to the lib9p `hfs9p*` sources, and that a candidate whose patches
or exporter sources changed runs `controlled` and `controlled_received
--scenario both` before its fill review. The hermetic test catches only
these two drifts; it builds nothing.

## Pre-window check 5 (Rocky, read-only)

At 2026-12-17T06:16:33Z (`receipts/rocky-check5.txt`):
`rpm -q glibc golang` gave `glibc-2.34-290.el9_9.3.x86_64` and
`golang-1.27.5-1.el9_9.x86_64`; `needs-restarting -r` exited 1 and lists
`glibc` ("Reboot is required"), as the plan expects. Nothing else was run
on Rocky. No candidate input or pin depends on Rocky's glibc or Go:
`grep -rni --exclude-dir=evidence golang` over `tools/lab`,
`tools/integration/{artifacts,linux9p,lib9p}` and
`docs/lab/zq3-fdescfs-window` finds only `daemon.py`'s GOPROXY line (the
workstation build), harness README notes and `controlled_received`'s
`golangci-lint` step; a grep for `2.34-`, `el9_9`, `glibc-2` and
`libc.so.6` finds only test fixtures and the pod fixture tests (T7's pod
lines are not in the d45 run, plan section 6 check 5). The daemon is built
for f3 and the kernel on the workstation.

## Repository pins

The j45 pin commit admits this candidate:
- retained9p `controller.py` and `rocky_kernel.py`: `ADMITTED` and
  `FD_ATTR` hold `88f79061…`, and `9cd7f951…` joins `SUPERSEDED` in both,
  with refusal texts;
- window `pins.json`, `build-record.json` and the recipe default
  `CANDIDATE` (`80288f37`), with their tests;
- `tools/lab/directlaunch/argv.py`'s `EXPORTER_SHA256` and the example
  spec `internal/runtimeprep/testdata/zq3-spec.json` (whose exporter
  digest `TestCheckArgvRecordAgreesWithG4` checks against the argv record)
  name the exporter `05d73364…`;
- the run-plan Candidate, Daemon, exporter and guest kernel rows, and the
  docs that name the current candidate.

The probe pin did not move (`installed.py` unchanged).

Final checks on the j45 worktree (`receipts/final-checks.tsv`, each in a
capped user scope, one at a time):
- `tools/lab` unittest discover: 689 tests, 12 failures, every one a
  SIGINT case of `test_guest_lock_probe_faults`, `test_check_lock_stream`,
  `test_guest_lock_probe_report` and `test_check_lock_report`. The check
  ran detached (`setsid nohup … &`), which starts its children with SIGINT
  ignored. Those four modules re-run in the foreground: 120 tests OK.
- retained9p unittest: 641 OK (1 skipped); `tools/integration/artifacts`
  unittest: 66 OK, again after the harness fix (its `OwnedInputPinTests`
  checks the moved pin); linux9p `test_harness_compat`,
  `test_retire_precondition`, `test_build` and `test_sweep`: 68 OK.
- `golangci-lint run ./...`: 2 issues, both in `internal/viewcontrol`
  (`t5_profile_test.go:169` QF1002, `controller.go:699` unused
  `sourceFits`). j45 changes no Go file, so they are on main `80288f37`.
- j45 changes no Go file (and no C file compiled by Go tests), so the task 445 rule
  required no `-race` run; the run below was extra. The task's one `-race` run, of the packages whose tests read the changed
  `zq3-spec.json`: `runtimeprep` ok, `controlledvalidation` ok (123 s);
  `controlledruntime` and `viewcontrol` hit `go test`'s default 10-minute
  timeout (the run left out the `-timeout 20m` that `Test-automation.md`
  asks for; the tests running at the deadline were
  `TestZQ3T1CredentialsReplayAlone` and the T5/ZQ3 pressure tests, none
  reading the exporter digest). Re-run once without `-race`, with
  `-timeout 30m`: both pass (365 s and 162 s).

## Not done

- **Nothing is booted.** f45's guest file is first read on a real boot in
  the d45 window's Phase 9 (plan section 6.1), and the exporter file after
  READY in Phase 8 (section 6.2).
- The daemon `6a367461…` has never run on f3 and still needs the f3
  observer check in the fill.
- The fill and its review wait for h45's merge; no fill was written.
- `mapped` (whose consumer also had the seven-value initializer) was
  not run; the fix covers it, and the harness sweep runs it.
