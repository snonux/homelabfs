# xz3 r35 rebuild (2026-12-14): zq3-r35 candidate 9d4d5af8

**Superseded on 2026-12-15** by the [r38 rebuild](../xz3-20261215-r38/README.md)
(`8a8770b9…`, source `43fbbcf5`; task 735). zq3-r35, zq3-r36 and zq3-r37
ran this candidate
([r37 record](../../../../../docs/lab/results/20261215-zq3-r37/README.md)).
zq3-r36 set the high-water mark (T1-T4, T6, T8-T10). zq3-r37 stopped at
T1 on a guest `EAGAIN` with no host claim (R37-1). a25's kernel config for
T7's pod (bpf and cgroup BPF; `POD_REQUIRED` refuses this candidate's r31
kernel) and z25's eagain-exit kernel line needed a new guest kernel, so r38
rebuilt the kernel and the daemon and reused the exporter. The tooling now
refuses this manifest as superseded, and `FD_ATTR` holds `8a8770b9…`
instead. The text below is the record as written before zq3-r35 ran.

**Candidate manifest
`9d4d5af8bd1924e223b16b9e269f1f3ea5cd6501abc565dfb5e9081b59476b08`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261214-r35/package`.
Source checkout and repository baseline: **main
`5ecabfd88c256fcd201ec45b3b21e4dd1f718002`** (after the 225 merge), with
no `inputs/repository-changes.patch` and no unmerged branch (wy4 and xy4
are parked and not in it). Previous candidate: r32
[`349e7ec8`](../xz3-20261212-r32/README.md), which zq3-r33 and zq3-r34
ran ([r34 record](../../../../../docs/lab/results/20261214-zq3-r34/README.md)):
T1 passed and was released; T2's case passed and was correlated, but its
release failed `EAGAIN` at the payload `stat` (R34-1, cause unproven,
[R34-1 note](../../../../../docs/lab/R34-1-release-eagain.md)).

**Only the CGO daemon has new bytes.** This is the r15 method, as for
r32: the daemon and, outside the package, the window artifacts were
rebuilt; the guest kernel and the native exporter are r32's, reused byte
for byte (the kernel is the r31 build, which r32 already reused). **Build
and offline admission only:** nothing ran on f3, Rocky or any VM, and no
SSH was used for the build. Nothing has been installed, booted or run.

| Part | sha256 | Since r32 `349e7ec8` |
|---|---|---|
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `3393c906d9199c095e6990b6f4872addac88bc26`, 12,207,552 bytes) | `dd18f811d7bf1ab280588a4ec6497788e7e18ff0772f7d26a8eb0bea83770517` | rebuilt twice from `5ecabfd8` (r32: `b7b884b6…`) |
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `c95c5de8c4eaad627ac8811c22bb2c35fdaf1b7de38b462638fb5f0c3f00aa15` | reused byte for byte |
| `linux/vmlinux` (GNU build ID `feefd6ba43170c214290cd563bbc877e7b45edf3`) | `5d5eca9ce3dcdcff728c3d51cea0ebedc2fd4a5a7c7b1c46355ca2738a54f321` | reused |
| `linux/System.map` / `Module.symvers` / `config` | `0a848d37…` / `32929a84…` / `1a4d2db1…` | reused, with the five modules and every `linux/` record |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte, with all 88 native files |
| Window test `controlledruntime.test` | `9f9d5160081996afdb8fd962330c211edb1f008a10c407e3e8f87faf95dbb175` | rebuilt (r32 `0d59d871…`) |
| Window helper `fdescfs-namespace` | `94546d77b89d5054e901459d2b1932751da3080abf4acfc7cb6645e55cf26cf0` | DWARF only; stripped `7872b1b4…`, as r32's |

## What changed in package content since `e3440e6`

- **Daemon.** 225 (R34-1: `controlledvalidation` counts each `Reserve`
  refused `WouldBlock` behind a PENDING operation of the same guest
  session and carries the latest one in OBSERVE `ClaimEvidence.Holds`:
  `Count`, `Op`/`No`, `HNo`/`HOp`/`HSt`, `LastMs`, `HeldMs`;
  `MaxClaimEvidenceBytes` 4744; the answer is unchanged, `REJECTED`
  `"WouldBlock"`) and 825 (r35 pre-mortem PM-8: the guest phase probe's
  SSH keepalive is `ServerAliveInterval=5`, `ServerAliveCountMax=2`, so
  the probe's own 10 s bound is the only bound), plus the journal, admin
  and other Go code it links that changed on `main`.
- **Not changed, so reused:** `git diff e3440e6 5ecabfd8` is empty over
  `tools/integration/linux9p` (its `tests/` included), over
  `tools/integration/artifacts/kernel.config` and every
  `tools/integration/artifacts/*.py` recipe, over
  `tools/integration/lib9p`, and over `go.mod`/`go.sum`. The packaged
  copy of `tools/integration/artifacts/README.md`
  (`inputs/admission-recipes/README.md`) changed because that README did
  (the r32 paragraph).
- The probe `internal/controlledruntime/probe/installed.py` did not
  change (`a9854c20…`), so `observer_key.py`'s `PROBE_SHA256` pin stays.

## Guest kernel (reused)

`kernel-recheck.sh` reran the r15 kernel checks under the `5ecabfd8`
tooling ([kernel-recheck.json](kernel-recheck.json)):
- `package.py check` and a full `admit.py` of `349e7ec8` (baseline
  `e3440e6`) passed;
- `compare_kernel.py` of r31's first kernel package against r31's second
  build (same O path) passed, and the record it wrote equals the packaged
  `linux/clean-repro.json` byte for byte;
- `check_abi_mismatch.py` on a copy of the reused `linux/` tree without
  `abi-negative.json` refused its controls, and the record it wrote
  equals the packaged one byte for byte;
- `stage-package.py` copied all 18 `linux/` files from `349e7ec8`, each
  checked against that manifest and against r31's first kernel build
  package (or, for `clean-repro.json`, r31's comparison record).

**Kernel config facts for zq3-r35** (read from `linux/config`, unchanged):
`CONFIG_SWAP`, `CONFIG_BPF_SYSCALL` and therefore `CONFIG_CGROUP_BPF` are
unset (425/a25: T7's fixture handles the missing swap files; a
`podman run` that needs cgroup-BPF device rules may still fail, which is a
T7 finding), and `CONFIG_KPROBES` is unset, so no kprobe or kretprobe
event is available in the test kernel (`CONFIG_UPROBE_EVENTS`,
`CONFIG_EVENT_TRACING` and `CONFIG_TRACEPOINTS` are set; `CONFIG_DEBUG_FS`
is unset). The PM-1 kernel log line for silent `-EAGAIN` exits needs a
kernel patch and is not in this candidate.

## CGO daemon and window artifacts

- **Toolchain.** clang, `ld.lld`, go1.27.4 and the wrapper `freebsd-cc`
  are unchanged since r32 (`toolchain.sha256` equal). The sysroot capture
  is still `c16fdc1c…`. The module cache was seeded from r32's; nothing
  was downloaded.
- **Daemon (`daemon.py`, r29 method).** `--prepare` and two forced builds
  from the clean worktree at `5ecabfd8` (1, 23 and 24 s, 6G scopes) were
  equal (`dd18f811…`).
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from
  `5ecabfd8`, recipe `4aeff6b1…`).** Two runs were equal, and the
  cross-built daemon is `dd18f811…`. The recipe verified the captured
  sysroot and ended with exit 0.

## Assembly and controls

- `stage-package.py` (r15 method, previous r32 `349e7ec8`) and
  [reuse.json](reuse.json):
  - 30 Linux inputs (patches with `series`, the source records and the
    notices) were reused byte for byte, each checked against its current
    source;
  - 18 kernel files and 88 native files were reused, and the 11 owned
    native sources are unchanged in the repository;
  - of the rebuilt daemon files, the four Go licences are identical and
    the daemon, its build record and its preparation record changed.
- Against `349e7ec8` the manifest changed in seven files: the daemon, its
  build and preparation records, `evidence/daemon-clean-repro.json`,
  `inputs/repository-source.json`, `installation-proposal.json` and
  `inputs/admission-recipes/README.md`. None was added or removed.
- `assemble.py` admitted `9d4d5af8…`, and the independent `admit.py`
  passed.
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `5ecabfd8` (`43ef7774…`, go1.27.4,
  `-trimpath`).

## Guest suites and gaps

- **Guest harness suites on the r35 tree** (each in a 6G user scope under
  the shared harness lock, from the clean worktree at `5ecabfd8`, on a
  reflink copy of r32's copy of the r31 prepared Linux tree): `view`,
  `view-pressure`, `capture`, `requests`, `dirty`, `controlled`,
  `object-check` and `controlled-provider` all exit 0 (4, 7, 4, 3, 3, 38,
  42 and 23 s).
- **`controlled_received --scenario both`:** see the
  [zq3-r35 fill](../../../../../docs/lab/results/20261214-zq3-r35-filled-plan/README.md#checks).
- **Repository pins:** the zq3-r35 pin commit admits this candidate
  (retained9p `controller.py`/`rocky_kernel.py` `ADMITTED` and `FD_ATTR`,
  the window `pins.json`, `build-record.json` and the recipe default
  `CANDIDATE`, their tests, and the run-plan rows). `argv.py`'s exporter
  pin and the runtime spec did not move.
- **Not yet run anywhere:** the daemon `dd18f811…` has never run on f3;
  its Reserve hold evidence and its probe keepalive have never run in the
  lab. The kernel booted in zq3-r31, zq3-r33 and zq3-r34, and the
  exporter ran in zq3-r29 to zq3-r34.
