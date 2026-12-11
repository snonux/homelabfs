# xz3 r29 rebuild (2026-12-05): zq3-r29 candidate f4669d5f

**Superseded on 2026-12-11** by the [r30 rebuild](../xz3-20261211-r30/README.md)
(`3b349df5…`, source `31e7803`) for zq3-r30. zq3-r29 ran this candidate
on 2026-12-06 ([record](../../../../../docs/lab/results/20261206-zq3-r29/README.md)).
The daemon `1ff46ea3…` passed the f3 observer check, the exporter
`4be8a0b9…` launched, and T1 passed, was correlated and released.
T2's `msync(MS_SYNC)` then ended ETIMEDOUT behind an ALL-scope recall
that stayed in DRAIN (R29-4; ou4 in the daemon). So r30 rebuilt the
daemon and, for dt4, bu4, bt4, ct4 and sv4, the guest kernel; the
exporter is reused. The tooling now refuses this manifest as
superseded, and `FD_ATTR` holds `3b349df5…` instead.

**Candidate manifest
`f4669d5ff6d4413b57f70c0dbb8dd78ecbb1b49f843f5dd07b914c50c4ceece5`**
(194 files). Source checkout and repository baseline: **main
`3564a527d5bf769499ff864e3ec425ffbb0899e8`** (4u4 merged), with no
`inputs/repository-changes.patch`. Previous candidate: r28 `86bc0cb7`,
which zq3-r28 ran.

All three parts were rebuilt. Nothing has been installed, booted or run
on f3 or Rocky yet.

| Part | sha256 | Since r28 `86bc0cb7` |
|---|---|---|
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `c3148d83dff76e812a6fdf829db596c2f2102f4b698083829896e1614d68ade5` | patches 0002, 0003, 0005 (kt4/et4, at4, 8r4) |
| `linux/vmlinux` (GNU build ID `162a8334cedb7948c506f156f4517ba53569a299`) | `4ffe2453da922cc35cc8320ae775df2fdcb8837c5e6cdabdeb7e72b3cd556ed1` | r28 build ID `1817bbb3…` |
| `linux/System.map` | `4a12b997e0960c2e2364ab353e27dc6bf5f6eadfb63d19d4f15e44c3317c46f1` | changed |
| `linux/config` | `692ed3fa048ec59704f554e3ddcea11b66e3f420e23489022b25387302fc1f6c` | the same |
| `linux/Module.symvers` | `3e0cd91f9a6da9b1ea92f33c9e1f8ebcd33a1b9b92226784b6e18bcb9f39e828` | new `hfs_*` exports; every module the same |
| CGO daemon `freebsd/hfs-controlled-runtime` | `1ff46ea34772b8c683f3e74ef966a63c7fcf365cc44a2ee15eef675e77c7a47b` | module path `git.buetow.org/homelabfs` (r28 `6d8719af…`) |
| Native exporter `freebsd/bhyve` (GNU build ID `ca95cf8e559f86aef78958076fa893697ef151e4`) | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | br4 `hfs9p.c`/`hfs9p.h` (r28 `8cadae40…`) |
| `freebsd/lib9p.a` | `112974b2a6e394be2aed1e5a7beb1504039b0402af22e405e205ab7b7a576a64` | changed |
| `freebsd/lib9p_pie.a` | `881f91f5770ad0b447159707199f0c3781bba36b7706ada67ffe8b064fb4f96b` | changed |
| `libvmmapi.a`, `libvmmapi_pie.a`, `bhyve-slirp-helper` | `47ea581b…`, `4cd317ab…`, `15eb3296…` | the same |

## Guest kernel

- `prepare.py` started a fresh tree from the cached pinned archive
  `4f3c00db…`. Then came two `kernel.py` builds at the same O path, each
  under a 4G/200% CPU user scope. The two builds ran from `66841e5`. From
  `66841e5` to `3564a52` only docs, `tools/lab` and the native guard
  changed, none of them a kernel input, and the kernel package records no
  commit.
- `compare_kernel.py`: "actual clean full kernel, bzImage, all
  modules/config/symvers and ABI byte-identical; unbooted". Both
  `build.json` are `0fd50ce1…`
  ([kernel-clean-repro.json](kernel-clean-repro.json)).
- `abi.py collect` returned rc 0 on both packages.
- `check_abi_mismatch.py` refused the module release, CRC and config
  mismatch controls.

## CGO daemon and window artifacts

- **Sysroot.** The FreeBSD cross sysroot had been deleted from the
  workstation, so it was read again from f3, read-only, on 2026-12-05 (f3
  still 15.1-RELEASE-p2). All 3,109 files matched the r24 record, so the
  capture is still `c16fdc1c…`. The wrapper `freebsd-cc` `ed9b79dd…` was
  restored from the r28 package's recipes.
- **Toolchain.** clang `b6f5b486…`, `ld.lld` `c4bde8f0…` and go1.27.4
  `770b0d2e…` are unchanged.
- **Daemon (`daemon.py`, r28 method).** Two forced builds from `3564a52`
  were equal. Builds from `66841e5` and `a6f9af8` gave the same bytes.
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from `3564a52`).**
  Two runs were equal:
  - `controlledruntime.test` `7489e8f2…`;
  - `fdescfs-namespace` `6be45a09…`, whose stripped copy `7872b1b4…` is the
    same as r28's;
  - the cross-checked daemon is `1ff46ea3…`.
- **Gap 3u4.** The recipe then exits 1: it hashes
  `sysroot-capture/sysroot.tar.gz` (`eff7cf7b…`) into `toolchain.sha256`,
  and that tarball is gone and cannot be made again byte for byte. It is
  not a build input. Task 3u4 tracks it, and it is not fixed here.

## Native exporter (r21 method, on f3)

br4 changed the owned `hfs9p.c` and `hfs9p.h`, so the exporter was rebuilt
on f3. The recipes are unchanged since r17, except `native_guard.py`: 4u4
(`e8d1b04e…`) counts free plus reclaimable ARC (size minus `c_min`) against
the same 3.5 GiB floor. The records are in
[native-build-records.json](native-build-records.json).

- **Earlier refusals.** The 34ddf37c guard refused twice for free pages,
  and both roots are kept:
  - r1, before it started anything: 1.47 GiB free;
  - r2, after Rocky's maintenance reboot: the samples fell from 4.41 to
    3.52 GiB in 1 s while it copied the source archive. The ZFS ARC grew
    into the free pages.
- **This build (r3).** Root `/var/tmp/hfs-xz3-20261205-r29-r3`, with
  pinned-key SSH only. There was no privilege, install, mount or VM
  action. Every stage ran under the guard: 1 CPU, 512 MiB, 20 minutes per
  stage. It was pinned to Rocky PID 21505, started `Sat Dec  5 15:18:59
  2026` UTC, with `rocky.conf` `c101adf1…`. Before and after were the
  same, and `vm list` showed only `rocky`.
- **Results.**
  - The two clean builds were equal in all 83 files.
  - Source inventory `9d835102…`, bundle `5c66357a…`, 8,670 source files.
  - lib9p `native-verify.sh` passed under the guard (rc 0, 18 s), with
    `fixtures.h` `679eba06…`, the same as the second r21 build's.
  - `collect-native.py` collected the package read-only.
- **Owned inputs.** `stage-package.py` checked that the repository's owned
  lib9p inputs equal the seed staged on f3. Only `hfs9p.c` and `hfs9p.h`
  differ from r28.

## Assembly and controls

- `stage-package.py` (second r21 layout, previous r28 `86bc0cb7`) and
  [reuse.json](reuse.json):
  - 25 Linux inputs were reused byte for byte, each checked against its
    current source: patches 0001 and 0004, series, and the notices;
  - 96 rebuilt or regenerated files are identical to r28;
  - the Go licence closure is unchanged.
- `assemble.py` admitted `f4669d5f…`, and the independent `admit.py` passed.
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `3564a52` (`80c1946d…`, go1.27.4,
  `-trimpath`). The earlier codex CGO0 binary no longer exists.

## Gaps

- **3u4:** the window recipe's toolchain line (above).
- **Guest suites (run after the first commit, harness lock, 6G scopes,
  from `3564a52`):**
  - **Passed first time:** view, view `--pressure`, capture, requests,
    dirty, controlled, `build.py --module-objects` and controlled_provider.
  - **controlled_received `--scenario both`, first run: did not finish (rc 1, 685 s).**
    The host stages shared the laptop with another agent's `go test -race`
    (load 17 to 22).
    - The `provider` stage passed.
    - In `wait-window`, `TestControlledReceivedActualWaitQueuedPoll`
      passed. `…WaitFirstYieldMissed` and `…WaitReleaseOverrun` failed:
      every attempt missed the 1 s WAIT window, and the multipoll EVENT
      receipt was missing after 4 attempts. These are timing tests, the
      same class r28 saw fail under load.
    - Then `run.py`'s own memory floor (MemAvailable below 8 GiB) stopped
      the next stage, so `passed-grant`, `advance` and the rest did not run.
  - The failed fixtures were kept under `/tmp/hfs04kernel-stfofrc7/`.
    They are gone: the laptop rebooted at about 23:53 local on
    2026-12-05 and `/tmp` was cleared. The quiet rerun below passed, so
    nothing depends on them; this section is their only record.
  - **The one rerun passed (rc 0, 4477 s).** It ran in a quiet window:
    it started at 17:50:28Z at load 4.77, with MemAvailable 25.3 GiB and
    no other `go test` or guest harness. It used the same command and
    tree (`3564a52`), a new output directory, the harness lock and a 6G
    scope. All 28 host stages returned `ok`:
    - `provider` and `wait-window` (WaitFirstYieldMissed 59.5 s and
      WaitReleaseOverrun 69.6 s both passed);
    - `passed-grant`, `advance` and the later stages, through `et4` and
      `path-tokens` (at4: 130 of 130 held-open stats, 20 and 63 tokens
      each forgotten).

    The load at its end (19:05Z) was 10.9. So the first run's two WAIT
    misses came from the load: the timing tests passed in the quiet
    window, and the stages the first run never reached passed too.
- **Repository pins:** `f015868` admits this candidate (retained9p
  `controller.py`/`rocky_kernel.py` `ADMITTED` and `FD_ATTR`, `argv.py`'s
  exporter pin, the window `pins.json`, `build-record.json` and the recipe
  default `CANDIDATE`, their tests, and the run-plan rows). The gates run
  on the fill are listed in the
  [zq3-r29 fill](../../../../../docs/lab/results/20261205-zq3-r29-filled-plan/README.md#checks).
- **Not yet run anywhere:** the exporter `4be8a0b9…` and the daemon
  `1ff46ea3…` have never run. The kernel has never booted.
