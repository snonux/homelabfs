# xz3 r30 rebuild (2026-12-11): zq3-r30 candidate 3b349df5

**Superseded on 2026-12-11** by the [r31 rebuild](../xz3-20261211-r31/README.md)
(`b30c2d27…`, source `bf7cfd2`) for zq3-r31. zq3-r30 ran this candidate
on 2026-12-11 ([record](../../../../../docs/lab/results/20261211-zq3-r30/README.md)).
The daemon `26d1f3a7…` passed the f3 observer check, and T1 to T4
passed, were correlated and released (T2 `sync` among them). A fill
defect left T6 to T11 unrun (R30-1), and the guest's ticks measured
slow (R30-3; 1y4's kernel config). So r31 rebuilt the guest kernel;
its daemon is this one byte for byte, and the exporter is reused. The
tooling now refuses this manifest as superseded, and `FD_ATTR` holds
`b30c2d27…` instead. The text below is the record as written before
zq3-r30 ran.

**Candidate manifest
`3b349df5572852fab13f0962b97d1be8ab3c5dada31bd864c11f745487d1a3e6`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261211-r30/package`.
Source checkout and repository baseline: **main
`31e780378c347a9d33e0f2abdc4f292dcf5b180a`**, with no
`inputs/repository-changes.patch` and no unmerged branch. Previous
candidate: r29 [`f4669d5f`](../xz3-20261205-r29/README.md), which zq3-r29
ran ([record](../../../../../docs/lab/results/20261206-zq3-r29/README.md)):
T1 passed and was released, then T2's `msync(MS_SYNC)` ended ETIMEDOUT
behind an ALL-scope recall that stayed in DRAIN (R29-4).

The guest kernel and the CGO daemon (with the window artifacts) were
rebuilt. The native exporter is reused byte for byte. **Build and offline
admission only:** nothing ran on f3, Rocky or any VM, and no SSH was used
for the build. Nothing has been installed, booted or run.

| Part | sha256 | Since r29 `f4669d5f` |
|---|---|---|
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `92901308d09be29d8f5501e171a70307c8f552295fa4ba16f2e79bccd1ed1b25` | patches 0003, 0004, 0005 (dt4, bu4, bt4, ct4, sv4) |
| `linux/vmlinux` (GNU build ID `d121fed2c854e512b8f335c100b6906acac33cd5`) | `e7cb95ed77b93fc3bd7ba74448a67f07ed311e616f3091d24576316bbc4dfe31` | r29 build ID `162a8334…` |
| `linux/System.map` | `c7b3ce621521abd63f388b21392d4e3e31be90994503f0618ab6468b48066f04` | changed |
| `linux/Module.symvers` | `0d3da6151327c5bfec10a9d7bdeec6753296d27c7edbf5c472683468027b09ae` | the CRCs of twelve `hfs_*` exports changed; no export was added or removed |
| `linux/config` | `692ed3fa048ec59704f554e3ddcea11b66e3f420e23489022b25387302fc1f6c` | the same; the five modules, `modules.order` and `modules.builtin*` are the same too |
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `98d5e1ed…`) | `26d1f3a7b1fd1206611b0eb96b17f4d45470e0652ede07db67a886c63a19c5f5` | ou4, rt4/8u4, mv4, sv4, uv4, tv4, px4 S2 (r29 `1ff46ea3…`) |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte, with all 88 native files |
| Window test `controlledruntime.test` | `e0516ce188b7dd02a97656b7b65011c502f2ef43b4d1166c76e5aeeeae0f3a6b` | rebuilt (r29 `7489e8f2…`) |
| Window helper `fdescfs-namespace` | `a8deca4e86fb67784afc1a4c0067f6935fde932547aeb1b25086b476311ba3ce` | DWARF only; stripped `7872b1b4…`, as r29's |

## What changed in package content since `3564a52`

- **Guest patches 0003, 0004 and 0005** (0001, 0002 and `series` are
  reused):
  - dt4: both charge-pressure lines end with the lane's Received credits;
  - bu4: the poll worker retries a VIEW_WAIT that was refused before it
    was sent;
  - bt4: an unused hfs dentry is not kept, so a removed or cached name
    holds no PATH token;
  - ct4: idle view families and the records of exited processes are
    released at each retirement round;
  - sv4 (guest part): a FORGET that the host refuses `NoSpace` does not
    block the mount.
- **Daemon:**
  - ou4: a bound DRAIN_WRITE parked on would-block resumes under QUERY
    (the R29-4 fix);
  - rt4, 8u4 and tv4: the credential rows of exited processes recycle;
  - mv4 and sv4: `SourceBytes` keeps a reserve for pin releases;
  - uv4: the host bounds a session's view families;
  - px4 (vv4 step S2): an optional `LiveFamilies` bound. No zq3 spec sets
    it, so legacy enrollments are byte-identical.
- **Not changed:** every owned lib9p input, `kernel.py`, `kernel.config`,
  `daemon.py` and `native_guard.py` (`e8d1b04e…`). So the exporter and its
  three f3 proof records are r29's, copied byte for byte.

## Guest kernel

- `prepare.py` started a fresh tree from the cached pinned archive. Then
  came two `kernel.py` builds at the same O path, each under a 4G user
  scope, from the clean worktree at `31e7803`. The first tree was moved
  aside before the repeat.
- **Timeout and resume (a load finding, not a build fault):** the first
  build's `vmlinux` stage hit `kernel.py`'s 1190 s `make` bound (1201 s).
  The build had started at 1-minute load 6.76, and other sessions' tests
  then took the laptop to load 20 to 25 on 8 cores. `kernel.py` returned
  only after the make process group was gone: the settle step found no
  make process on the O tree (waited 0 s, `settle.log`). The one resume
  `r1` on the same O tree finished `vmlinux` (531 s), then `image-modules`
  and `collect`. The repeat build needed no resume (`vmlinux` 1040 s).
  Stages: `steps.tsv` in the run root.
- `compare_kernel.py`: "actual clean full kernel, bzImage, all
  modules/config/symvers and ABI byte-identical; unbooted". Both
  `build.json` are `798bc49d…`
  ([kernel-clean-repro.json](kernel-clean-repro.json)).
- `abi.py collect` returned rc 0 on both packages.
- `check_abi_mismatch.py` refused the module release, CRC and config
  mismatch controls.

## CGO daemon and window artifacts

- **Toolchain.** clang `b6f5b486…`, `ld.lld` `c4bde8f0…`, go1.27.4
  `770b0d2e…` and the wrapper `freebsd-cc` `ed9b79dd…` are unchanged. The
  sysroot capture is still `c16fdc1c…`.
- **Daemon (`daemon.py`, r29 method).** Two forced builds from `31e7803`
  were equal (`26d1f3a7…`).
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from
  `31e7803`, recipe `c34020da…`).** Two runs were equal, and the
  cross-built daemon is `26d1f3a7…`.
- **3u4 works.** The recipe verified the captured sysroot (3,109 files
  against `capture.json`) and ended with exit 0. `toolchain.sha256` has
  five lines: the wrapper, `go`, `clang`, `ld.lld` and `capture.json`.
  The archive `sysroot.tar.gz` is absent and is not a build input.

## Assembly and controls

- `stage-package.py` (r28 method for a reused exporter, previous r29
  `f4669d5f`) and [reuse.json](reuse.json):
  - 25 Linux inputs were reused byte for byte, each checked against its
    current source: patches 0001 and 0002, `series`, and the notices;
  - 88 native files were reused, and the 11 owned native sources are
    unchanged in the repository;
  - 15 rebuilt or regenerated files are identical to r29, and 15 changed;
  - the Go licence closure is unchanged.
- `assemble.py` admitted `3b349df5…`, and the independent `admit.py` passed.
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `31e7803` (`ae743725…`, go1.27.4,
  `-trimpath`).

## Gaps

- **Guest harness suites on the r30 tree** (r29's set, each in a 6G user
  scope under the shared harness lock, from the clean worktree at
  `31e7803`): `view`, `view-pressure`, `capture`, `requests`, `dirty`,
  `controlled`, `object-check` and `controlled-provider` all exit 0
  (7, 10, 4, 3, 3, 52, 75 and 24 s).
- **`controlled_received --scenario both` has not run.** It needs about
  75 minutes on a quiet laptop (r29's first try failed its 1 s WAIT
  windows at load 17 to 22). A bounded wait for a quiet window (1-minute
  load below 8, no other test, 12 GiB available) was still open when the
  fill was committed, with the load at 8 to 25 from other sessions. If it
  runs later, its result belongs in the run record or a follow-up commit.
- **Repository pins:** the zq3-r30 pin commit admits this candidate
  (retained9p `controller.py`/`rocky_kernel.py` `ADMITTED` and `FD_ATTR`,
  the window `pins.json`, `build-record.json` and the recipe default
  `CANDIDATE`, their tests, and the run-plan rows). `argv.py`'s exporter
  pin and the runtime spec did not move. The gates run on the fill are
  listed in the
  [zq3-r30 fill](../../../../../docs/lab/results/20261211-zq3-r30-filled-plan/README.md#checks).
- **Not yet run anywhere:** the daemon `26d1f3a7…` has never run, and the
  kernel has never booted. The exporter `4be8a0b9…` ran in zq3-r29.
