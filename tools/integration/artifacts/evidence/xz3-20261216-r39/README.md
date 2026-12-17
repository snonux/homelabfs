# xz3 r39 rebuild (2026-12-16): next zq3 candidate 9cd7f951

**Superseded on 2026-12-17** by the [d45 rebuild](../xz3-20261217-d45/README.md)
(`88f79061…`, source `80288f37`; task j45). zq3-r39 and zq3-r40 ran this
candidate ([r39](../../../../../docs/lab/results/20261216-zq3-r39/README.md),
[r40](../../../../../docs/lab/results/20261216-zq3-r40/README.md)); r40 ran
the whole planned matrix (T5 deferred). The d45 recall timing diagnostic
needs c45's OBSERVE `recall_timings`, f45's exporter and guest timing
records and g45's State hashing cut, so d45 rebuilt all three parts. The
tooling now refuses this manifest as superseded, and `FD_ATTR` holds
`88f79061…` instead. The text below is the record as written.

**Candidate manifest
`9cd7f9511f3c48b450f07751624fc377ffbff3ccb6c2334b3471a9ed4f55b716`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261216-r39/package`
(task y35). Source checkout and repository baseline: **main
`1a9c605ba14f573ecbd6ab8abc2366f0feee49fd`** (after the w35 and x35
merges), with no `inputs/repository-changes.patch` and no unmerged
branch. Previous candidate: r38 [`8a8770b9`](../xz3-20261215-r38/README.md),
which zq3-r38 ran
([record](../../../../../docs/lab/results/20261216-zq3-r38/README.md)):
T1-T4 and T8 passed, T7 failed on its pod harness (R38-1), and T9 came out
`inconsistent` because an ALL-scope recall waited for the blocked m0
(R38-3).

**Only the CGO daemon has new bytes.** This is the r35 method: the daemon
and, outside the package, the window artifacts were rebuilt; the guest
kernel and the native exporter are r38's, reused byte for byte. **Build
and offline admission only:** nothing ran on f3, Rocky or any VM, and no
SSH was used. Nothing has been installed, booted or run. The next zq3
fill (zq3-r39) qualifies the daemon. The kernel is r38's, which already
booted in zq3-r38.

| Part | sha256 | Since r38 `8a8770b9` |
|---|---|---|
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `e0cee6d5b163863c13f9e99792ed6b7b86d9ecfa`, 12,304,048 bytes) | `597d6ad7161cbbf820f43504c7fe846c614eb1f00b0db58bee6ee24eca835fcd` | rebuilt twice from `1a9c605b` (r38: `8c936d1e…`) |
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `067fae10a7dda373fdcdcc26860390e2f0ca41bde090ca3327f64e490eb38a48` | reused byte for byte |
| `linux/vmlinux` (GNU build ID `04b09fb2d1029a0c84fc3111583c91dcdda3712d`) | `8508207c5a77e8a5d1517feb439213dd72573b7ba424e926118703c1fb1648b4` | reused |
| `linux/System.map` / `Module.symvers` / `config` | `43454b69…` / `8c20c79d…` / `799539e5…` | reused, with the five modules and every `linux/` record |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte, with all 88 native files |
| Window test `controlledruntime.test` | `a6d2957658ddf7dd0830ca9c7a1f02665a334f9e336cc1fe6804fc82064b911d` | rebuilt (r38 `9fdfc487…`) |
| Window helper `fdescfs-namespace` | `3dd8f2cf782015bff3e78680fdfeaca8f37c960427db25bfc13b76e7c3313bb7` | DWARF only. Stripped, it is `7872b1b4…`, the same as r38's |

## What changed in package content since `43fbbcf5`

- **Daemon.** `git diff --name-only 43fbbcf5 1a9c605b`, limited to the
  package directories in the daemon's `GOOS=freebsd go list -deps` and
  with tests excluded, gives 17 Go files. The set of linked packages is
  the same as r38's. The changes come from four merges:
  - w35 (R38-3): a recall no longer waits forever on a session that holds
    only observation leases and stays silent; after 60 s it is fenced and
    its leases are revoked (`internal/viewcontrol/participant_fence.go`,
    the new `unstopped_fence.go`, `internal/controlledruntime/facts.go`);
  - x35: a token-free per-lease summary in OBSERVE's ledger evidence
    (session, kind, mode, targeted, active; at most 8 rows, with counts by
    kind) (`internal/viewcontrol/evidence.go`);
  - 435: the R11 daemon serve path, off by default
    (`internal/daemoncli/{allorigin,authority,cli,config,replserve,replserve_loops}.go`,
    `internal/normalnode/{closure,empty_baseline,node,replication,roles,serve}.go`);
  - the normalnode lint fix (`internal/normalnode/carrier_socket.go`).

  The zq3 spec does not turn the R11 serve path on.
- **Not changed, so reused:** `git diff 43fbbcf5 1a9c605b` is empty over
  the guest patches with `series`, `linux9p/source.json`,
  `linux9p/prepare.py`, `artifacts/kernel.config`, `artifacts/kernel.py`
  and every other `tools/integration/artifacts/*.py` recipe, over
  `tools/integration/lib9p`, and over `go.mod`/`go.sum`. Under
  `tools/integration/linux9p` only `build.py` (d35's `tree_bytes()`
  fix), `test_build.py`, `README.md` and the et4 harness test
  `tests/controlled_received/et4_test.inc` (c35) changed, and none of
  them is a kernel input. `daemon.py`, `daemon_cgo.py`, `native_guard.py`
  and `tools/lab/fdescfs-namespace.c` did not change either. So the
  exporter and its three f3 proof records are r29's, copied byte for
  byte. The packaged copy of `tools/integration/artifacts/README.md`
  (`inputs/admission-recipes/README.md`) changed because that README did
  (the r38 paragraph).
- The probe `internal/controlledruntime/probe/installed.py` did not
  change, so `observer_key.py`'s `PROBE_SHA256` pin stays.

## Guest kernel (reused)

`kernel-recheck.sh` reran the r35 kernel checks under the `1a9c605b`
tooling ([kernel-recheck.json](kernel-recheck.json)):
- `package.py check` and a full `admit.py` of `8a8770b9` (baseline
  `43fbbcf5`) passed;
- `compare_kernel.py` of r38's first kernel package against r38's second
  build (same O path) passed, and the record it wrote equals the packaged
  `linux/clean-repro.json` byte for byte;
- `check_abi_mismatch.py` on a copy of the reused `linux/` tree without
  `abi-negative.json` refused its controls, and the record it wrote
  equals the packaged one byte for byte;
- `stage-package.py` copied all 18 `linux/` files from `8a8770b9`, each
  checked against that manifest and against r38's first kernel build
  package (or, for `clean-repro.json`, r38's comparison record).

The kernel config facts are r38's: `CONFIG_BPF_SYSCALL`,
`CONFIG_CGROUP_BPF` and `CONFIG_CGROUP_DEVICE` are set, `CONFIG_SWAP` and
`CONFIG_KPROBES` are unset. The kernel booted in zq3-r38, where no
`eagain-exit` line appeared.

## CGO daemon and window artifacts

- **Toolchain.** clang, `ld.lld`, go1.27.4 and the wrapper `freebsd-cc`
  are unchanged since r38 (`toolchain.sha256` equal; the daemon build
  records differ only in the artifact, the paths, the Go dependency
  hashes, the build IDs and the repository). The sysroot capture is still
  `c16fdc1c…`. The module cache was seeded from r38's, and nothing was
  downloaded.
- **Daemon (`daemon.py`, r29 method).** `--prepare` and two forced builds
  from the clean worktree at `1a9c605b` (2, 21 and 23 s, in 6G scopes)
  gave the same bytes (`597d6ad7…`).
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from
  `1a9c605b`, recipe `e57a2a25…`, before its default moved).** Two runs
  gave the same bytes, and the cross-built daemon is `597d6ad7…`. The
  recipe verified the captured sysroot and ended with exit 0.

## Assembly and controls

- `stage-package.py` (the r35 method, with r38 `8a8770b9` as the previous
  candidate) and [reuse.json](reuse.json):
  - 30 Linux inputs (patches with `series`, the source records and the
    notices) were reused byte for byte, each checked against its current
    source (the repository, and a reflink copy of r38's prepared tree);
  - 18 kernel files and 88 native files were reused, and the 11 owned
    native sources are unchanged in the repository;
  - of the rebuilt daemon files, the four Go licences are identical, and
    the daemon, its build record and its preparation record changed.
- Against `8a8770b9` the manifest changed in seven files: the daemon, its
  build and preparation records, `evidence/daemon-clean-repro.json`,
  `inputs/repository-source.json`, `installation-proposal.json` and
  `inputs/admission-recipes/README.md`. None was added or removed.
- `assemble.py` admitted `9cd7f951…`, and the independent `admit.py`
  passed (`container_verified`, `full_components_verified`, not booted
  or installed).
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `1a9c605b` (`2ce3e072…`, go1.27.4,
  `-trimpath`).

## Guest suites and gaps

- **Guest harness suites on the r39 tree** (each in a 6G user scope under
  the shared harness lock, from the clean worktree at `1a9c605b`, on a
  reflink copy of the r38 prepared tree): `view`, `view-pressure`,
  `capture`, `requests`, `dirty`, `controlled`, `object-check` and
  `controlled-provider` all exited 0 (4, 5, 4, 2, 3, 31, 45 and 18 s), each
  on its first run.
- **`controlled_received --scenario both` passed (rc 0) on its first and
  only run**: all 33 scenarios passed (`receipt.json` written, 33
  stages), with 65 Go tests passed and none failed, in 2,876 s (12:17:20Z
  to 13:05:16Z; no laptop suspend fell inside it). `et4`'s
  `TestControlledReceivedActualEt4InodeSites` passed in 29.7 s. It ran as
  one copy, in a 6G user scope under the shared harness lock, from the
  clean worktree at `1a9c605b` (which carries c35's et4 fix), launched
  detached (`setsid nohup cr-run.sh cr-both`). The start rule was c35's:
  the lock free, no other `go test`, the 1-minute load below 4 on two
  readings 60 s apart (1.18 and 0.43 at 12:16:20Z and 12:17:20Z), and
  26.2 GB available; the load was 1.76 at its end. The pin commit
  (`50de7dfb`) was pushed while it ran, at the orchestrator's request;
  only the four pin test modules (136 tests, niced, in a 1-CPU scope) ran
  beside it. The result changes no pin.
- **Repository pins:** the r39 pin commit admits this candidate. It moves
  retained9p `controller.py`/`rocky_kernel.py` `ADMITTED` and `FD_ATTR`,
  and `8a8770b9` joins `SUPERSEDED` in both. It also moves the window
  `pins.json`, `build-record.json` and the recipe default `CANDIDATE`,
  their tests, and the run-plan rows. `argv.py`'s exporter pin, the probe
  pin and the runtime spec did not move. Checks after the suite: retained9p
  619 tests OK (1 skipped), tools/lab 670 OK (3 skipped),
  `golangci-lint run ./...` 0 issues. No Go code changed, so there was no
  Go `-race` run.
- **Not yet run anywhere:** the daemon `597d6ad7…` has never run on f3 and
  still needs the f3 observer check; w35's fence and x35's lease summary
  have never run in the lab. The kernel booted in zq3-r38, and the
  exporter ran in zq3-r29 to zq3-r38. The next zq3 fill (zq3-r39)
  qualifies the daemon.
