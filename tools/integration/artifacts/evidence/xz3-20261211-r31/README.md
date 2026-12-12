# xz3 r31 rebuild (2026-12-11): zq3-r31 candidate b30c2d27

**Superseded on 2026-12-12** by the [r32 rebuild](../xz3-20261212-r32/README.md)
(`349e7ec8…`, source `e3440e6`) for zq3-r32. zq3-r31 ran this candidate
on 2026-12-12 ([record](../../../../../docs/lab/results/20261212-zq3-r31/README.md)).
The daemon `26d1f3a7…` passed the f3 observer check again, the kernel's
ticks measured 1.0000 of HZ, and T1 passed and was released. T2 failed
when one failed guest phase probe fenced the guest admission for good
(R31-1; by4 and cy4). So r32 rebuilt only the daemon; its guest kernel
is this one byte for byte, and the exporter is reused. The tooling now
refuses this manifest as superseded, and `FD_ATTR` holds `349e7ec8…`
instead. The text below is the record as written before zq3-r31 ran.

**Candidate manifest
`b30c2d27948951655c1c0540ca2f4eced7e50ab1a6a1c75e6a1f6b3974bda291`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261211-r31/package`.
Source checkout and repository baseline: **main
`bf7cfd28af69b52c5dd5f767adf7d9e68061a3e6`**, with no
`inputs/repository-changes.patch` and no unmerged branch. qx4 is not in
it: `bf7cfd2` is `main` before qx4 was merged (`a67be66`, later the same
day). Previous candidate: r30 [`3b349df5`](../xz3-20261211-r30/README.md),
which zq3-r30 ran
([record](../../../../../docs/lab/results/20261211-zq3-r30/README.md)):
T1 to T4 passed and were released, a fill defect left T6 to T11 unrun
(R30-1), and the guest's tick counter ran at 0.68 to 0.95 of its nominal
rate (R30-3).

**Only the guest kernel has new bytes.** The CGO daemon was rebuilt and
is r30's byte for byte. The window artifacts were rebuilt with it. The
native exporter is reused byte for byte. **Build and offline admission
only:** nothing ran on f3, Rocky or any VM, and no SSH was used for the
build. Nothing has been installed, booted or run.

| Part | sha256 | Since r30 `3b349df5` |
|---|---|---|
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `c95c5de8c4eaad627ac8811c22bb2c35fdaf1b7de38b462638fb5f0c3f00aa15` | 1y4's config (a one-shot tick), rx4 and zx4 (patches 0003, 0004, 0005) |
| `linux/vmlinux` (GNU build ID `feefd6ba43170c214290cd563bbc877e7b45edf3`) | `5d5eca9ce3dcdcff728c3d51cea0ebedc2fd4a5a7c7b1c46355ca2738a54f321` | r30 build ID `d121fed2…` |
| `linux/System.map` | `0a848d3733293de9a7891b7130484b7fe17070539f7d76f785d2b99b7de90f6d` | changed |
| `linux/Module.symvers` | `32929a84469157139d1e151c3fdc3b62e00409c7f812a6b22f120e829ac62564` | 7,303 exports (r30: 7,300): `hrtimer_resolution`, `get_cpu_idle_time_us` and `get_cpu_iowait_time_us` are new, none was removed, and 4,629 CRCs changed with the config |
| `linux/config` | `1a4d2db111827e261349060b23a5e763da6f2bcf0d2b904898c2a16f50f4efb5` | changed (r21 to r30: `692ed3fa…`); the five modules have new bytes too; `modules.order` and `modules.builtin*` are the same |
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `98d5e1ed…`) | `26d1f3a7b1fd1206611b0eb96b17f4d45470e0652ede07db67a886c63a19c5f5` | rebuilt twice from `bf7cfd2`: **the same bytes as r30's** |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte, with all 88 native files |
| Window test `controlledruntime.test` | `f4def3d3690e2993121e48c3e4acea00e04ae477cb7dd58d9e87acf950c6b6d7` | rebuilt (r30 `e0516ce1…`): its tests changed |
| Window helper `fdescfs-namespace` | `ac0c3bbb9cfe2d5ad53c4a01fb7396aa9de8a4247562e6ef945e90ef594ca5b8` | DWARF only; stripped `7872b1b4…`, as r30's |

## What changed in package content since `31e7803`

- **Guest kernel config (1y4, the R30-3 fix).** The config fragment
  `kernel.config` (`ae1cd44e…`) now sets `CONFIG_NO_HZ_IDLE=y` and
  `CONFIG_HIGH_RES_TIMERS=y`. The resolved config has
  `CONFIG_TICK_ONESHOT=y`, `CONFIG_NO_HZ_IDLE=y`,
  `CONFIG_HIGH_RES_TIMERS=y`, `CONFIG_HZ=250` and no
  `CONFIG_HZ_PERIODIC`. With a one-shot tick the kernel adds every jiffy
  the clocksource says has passed, so a lost tick interrupt no longer
  slows jiffies. `kernel.py` checks the resolved config against its
  `TICK_REQUIRED` list and refuses a periodic one.
- **Guest patches 0003, 0004 and 0005** (0001, 0002 and `series` are
  reused):
  - rx4: the guest parses an optional bound on live families in the
    signed enrollment and counts live families. No zq3 spec sets that
    bound, so nothing enables it;
  - zx4: `hfs_artifact_mount` is split into smaller functions, and the
    position of that optional field in the enrollment text is pinned.
- **Daemon: no change in its bytes.** Between `31e7803` and `bf7cfd2`
  only Go tests and docs changed in what it links. Both rebuilds equal
  r30's `26d1f3a7…`.
- **Not changed:** every owned lib9p input, `daemon.py` and
  `native_guard.py`. So the exporter and its three f3 proof records are
  r29's, copied byte for byte.

## Guest kernel

- `prepare.py` started a fresh tree from the cached pinned archive. Then
  came two `kernel.py` builds at the same O path, each under a 4G user
  scope, from the clean worktree at `bf7cfd2`. The first tree was moved
  aside before the repeat.
- **No stage hit a bound and no build needed a resume.** `vmlinux` took
  490 s and 463 s (`steps.tsv` in the run root).
- `compare_kernel.py`: "actual clean full kernel, bzImage, all
  modules/config/symvers and ABI byte-identical; unbooted". Both
  `build.json` are `444aaa15…`
  ([kernel-clean-repro.json](kernel-clean-repro.json)).
- `abi.py collect` returned rc 0 on both packages.
- `check_abi_mismatch.py` refused the module release, CRC and config
  mismatch controls.

## CGO daemon and window artifacts

- **Toolchain.** clang, `ld.lld`, go1.27.4 and the wrapper `freebsd-cc`
  are unchanged since r30. The sysroot capture is still `c16fdc1c…`.
- **Daemon (`daemon.py`, r29 method).** Two forced builds from `bf7cfd2`
  were equal (`26d1f3a7…`), and equal to r30's.
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from
  `bf7cfd2`, recipe `f8100e99…`).** Two runs were equal, and the
  cross-built daemon is `26d1f3a7…`. The recipe verified the captured
  sysroot and ended with exit 0.

## Assembly and controls

- `stage-package.py` (r28 method for a reused exporter, previous r30
  `3b349df5`) and [reuse.json](reuse.json):
  - 25 Linux inputs were reused byte for byte, each checked against its
    current source;
  - 88 native files were reused, and the 11 owned native sources are
    unchanged in the repository;
  - 10 rebuilt or regenerated files are identical to r30, and 20 changed;
  - the Go licence closure is unchanged.
- `assemble.py` admitted `b30c2d27…`, and the independent `admit.py` passed.
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `bf7cfd2` (`5dd4127a…`, go1.27.4,
  `-trimpath`).

## Guest suites and gaps

- **Guest harness suites on the r31 tree** (each in a 6G user scope under
  the shared harness lock, from the clean worktree at `bf7cfd2`): `view`,
  `view-pressure`, `capture`, `requests`, `dirty`, `controlled`,
  `object-check` and `controlled-provider` all exit 0 (3, 6, 3, 3, 2, 29,
  41 and 21 s).
- **`controlled_received --scenario both`:** exit 0 on its first and only
  run (one copy, 2,874 s, in a 6G scope under the shared harness lock).
  Start rule: 1-minute load 1.90 and 1.20 on two readings 60 s apart, 25.6
  GiB available; no other `go test` ran at its start or end. The fill's
  own unit tests and two small Go builds ran beside it for a few minutes,
  and it passed with them.
- **Repository pins:** the zq3-r31 pin commit admits this candidate
  (retained9p `controller.py`/`rocky_kernel.py` `ADMITTED` and `FD_ATTR`,
  the window `pins.json`, `build-record.json` and the recipe default
  `CANDIDATE`, their tests, and the run-plan rows). `argv.py`'s exporter
  pin and the runtime spec did not move. The gates run on the fill are
  listed in the
  [zq3-r31 fill](../../../../../docs/lab/results/20261211-zq3-r31-filled-plan/README.md#checks).
- **Not yet run anywhere:** the kernel `feefd6ba…` has never booted. The
  daemon bytes ran in zq3-r30, and the exporter in zq3-r29 and zq3-r30.
