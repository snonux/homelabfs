# xz3 r32 rebuild (2026-12-12): zq3-r32 candidate 349e7ec8

**Superseded on 2026-12-14** by the [r35 rebuild](../xz3-20261214-r35/README.md)
(`9d4d5af8…`, source `5ecabfd8`) for zq3-r35. zq3-r33 and zq3-r34 ran this
candidate on 2026-12-13 and 2026-12-14
([r34 record](../../../../../docs/lab/results/20261214-zq3-r34/README.md)).
The daemon `b7b884b6…` passed the f3 observer check in both runs, live
family mode ran, and T1 passed and was released in both. In zq3-r34 T2's
case passed but its release failed `EAGAIN` at the payload `stat` (R34-1,
cause unproven; 225 adds host-side Reserve hold evidence, and 825 the
probe keepalive of PM-8). So r35 rebuilt only the daemon; its guest
kernel and exporter are this candidate's, byte for byte. The tooling now
refuses this manifest as superseded, and `FD_ATTR` holds `9d4d5af8…`
instead. The text below is the record as written before zq3-r33 ran.

**Candidate manifest
`349e7ec8dea9d819f05281211c2ec392346173a285d9b17f88c75fb4d98f8ef9`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261212-r32/package`.
Source checkout and repository baseline: **main
`e3440e6f1fe8027ffccb6d9e35484411b204498e`** (the cy4 merge), with no
`inputs/repository-changes.patch` and no unmerged branch. Previous
candidate: r31 [`b30c2d27`](../xz3-20261211-r31/README.md), which zq3-r31
ran ([record](../../../../../docs/lab/results/20261212-zq3-r31/README.md)):
T1 passed and was released; T2 failed when one failed guest phase probe
fenced the guest admission for the rest of the run (R31-1).

**Only the CGO daemon has new bytes.** This is the r15 method: the daemon
and, outside the package, the window artifacts were rebuilt; the guest
kernel and the native exporter are r31's, reused byte for byte. **Build
and offline admission only:** nothing ran on f3, Rocky or any VM, and no
SSH was used for the build. Nothing has been installed, booted or run.

| Part | sha256 | Since r31 `b30c2d27` |
|---|---|---|
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `a2b563b3094a9176381235538d8723556f9b910d`, 12,061,656 bytes) | `b7b884b6aec0cfcc6b4a28b7c257b439f5187258205bc5ba1a45ddaf1fdcfda7` | rebuilt twice from `e3440e6` (r31: `26d1f3a7…`) |
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `c95c5de8c4eaad627ac8811c22bb2c35fdaf1b7de38b462638fb5f0c3f00aa15` | reused byte for byte |
| `linux/vmlinux` (GNU build ID `feefd6ba43170c214290cd563bbc877e7b45edf3`) | `5d5eca9ce3dcdcff728c3d51cea0ebedc2fd4a5a7c7b1c46355ca2738a54f321` | reused |
| `linux/System.map` / `Module.symvers` / `config` | `0a848d37…` / `32929a84…` / `1a4d2db1…` | reused, with the five modules and every `linux/` record |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte, with all 88 native files |
| Window test `controlledruntime.test` | `0d59d8715a8359f8c0692c8b7894bf45a675b4f79a60a14b30ba5fee74b2cf94` | rebuilt (r31 `f4def3d3…`) |
| Window helper `fdescfs-namespace` | `5fc9aff8db61ddf3dd9b57552c7fa364326aaae26ff8c9570c6e89ceea12e5f7` | DWARF only; stripped `7872b1b4…`, as r31's |

## What changed in package content since `bf7cfd2`

- **Daemon.** qx4 (vv4 S3 on the host, with N3's `mergeExited`), by4
  (a failed guest phase probe returns a `GuestProbeError` with its exit
  status, a stderr excerpt and a `GUEST_PROBE:<reason>` class;
  `probe/installed.py` retries within its bound, pin `a9854c20…`), cy4 (a
  probe that did not complete an observation, class `SSH`, `TIMEOUT`,
  `START` or `UNSTABLE`, runs once more 200 ms later inside the caller's
  remaining deadline; a recovered retry is recorded in the lifecycle
  OBSERVE admission evidence as `probe_retries` and `last_probe_retry`),
  tx4 and 1x4 (live family retirement under a signed `LiveFamilies` bound;
  the zq3 spec at `e3440e6` signs 92), and 6y4, 8y4, sx4, 5y4 and ay4.
- **Not changed, so reused:** `git diff bf7cfd2 e3440e6` is empty over
  `tools/integration/linux9p` outside `tests/` and `README.md`, over
  `tools/integration/artifacts/kernel.config` and every
  `tools/integration/artifacts/*.py` recipe, over
  `tools/integration/lib9p`, and over `go.mod`/`go.sum`. The packaged
  copy of `tools/integration/artifacts/README.md`
  (`inputs/admission-recipes/README.md`) changed because that README did.

## Guest kernel (reused)

`kernel-recheck.sh` reran the r15 kernel checks under the `e3440e6`
tooling, from the r31 run root, before the reuse
([kernel-recheck.json](kernel-recheck.json)):
- `package.py check` and a full `admit.py` of `b30c2d27` (baseline
  `bf7cfd2`) passed;
- `compare_kernel.py` of r31's first kernel package against r31's second
  build (same O path) passed, and the record it wrote equals the packaged
  `linux/clean-repro.json` byte for byte;
- `check_abi_mismatch.py` on a copy of the reused `linux/` tree without
  `abi-negative.json` refused its four controls, and the record it wrote
  equals the packaged one byte for byte;
- `stage-package.py` copied all 18 `linux/` files from `b30c2d27`, each
  checked against that manifest and against r31's first kernel build
  package (or, for `clean-repro.json`, r31's comparison record).

The guest suites ran again on this tree (below), because the harness tests
under `tools/integration/linux9p/tests` changed.

## CGO daemon and window artifacts

- **Toolchain.** clang, `ld.lld`, go1.27.4 and the wrapper `freebsd-cc`
  are unchanged since r31. The sysroot capture is still `c16fdc1c…`. The
  module cache was seeded from r31's; nothing was downloaded.
- **Daemon (`daemon.py`, r29 method).** `--prepare` and two forced builds
  from the clean worktree at `e3440e6` (1, 19 and 20 s, 6G scopes) were
  equal (`b7b884b6…`).
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from
  `e3440e6`, recipe `2be2867c…`).** Two runs were equal, and the
  cross-built daemon is `b7b884b6…`. The recipe verified the captured
  sysroot and ended with exit 0.

## Assembly and controls

- `stage-package.py` (r15 method, previous r31 `b30c2d27`) and
  [reuse.json](reuse.json):
  - 30 Linux inputs (patches with `series`, the source records and the
    notices) were reused byte for byte, each checked against its current
    source;
  - 18 kernel files and 88 native files were reused, and the 11 owned
    native sources are unchanged in the repository;
  - of the rebuilt daemon files, the four Go licences are identical and
    the daemon, its build record and its preparation record changed.
- Against `b30c2d27` the manifest changed in seven files: the daemon, its
  build and preparation records, `evidence/daemon-clean-repro.json`,
  `inputs/repository-source.json`, `installation-proposal.json` and
  `inputs/admission-recipes/README.md`. None was added or removed.
- `assemble.py` admitted `349e7ec8…`, and the independent `admit.py`
  passed.
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `e3440e6` (`2e3501bb…`, go1.27.4,
  `-trimpath`).

## Guest suites and gaps

- **Guest harness suites on the r32 tree** (each in a 6G user scope under
  the shared harness lock, from the clean worktree at `e3440e6`, on a
  reflink copy of r31's prepared Linux tree): `view`, `view-pressure`,
  `capture`, `requests`, `dirty`, `controlled`, `object-check` and
  `controlled-provider` all exit 0 (3, 6, 3, 3, 2, 34, 42 and 18 s).
- **`controlled_received --scenario both`:** see the
  [zq3-r32 fill](../../../../../docs/lab/results/20261212-zq3-r32-filled-plan/README.md#checks).
- **Repository pins:** the zq3-r32 pin commit admits this candidate
  (retained9p `controller.py`/`rocky_kernel.py` `ADMITTED` and `FD_ATTR`,
  the window `pins.json`, `build-record.json` and the recipe default
  `CANDIDATE`, their tests, and the run-plan rows). `argv.py`'s exporter
  pin and the runtime spec did not move.
- **Not yet run anywhere:** the daemon `b7b884b6…` has never run on f3;
  its probe retry and live family retirement have never run in the lab.
  The kernel booted in zq3-r31, and the exporter ran in zq3-r29 to
  zq3-r31.
