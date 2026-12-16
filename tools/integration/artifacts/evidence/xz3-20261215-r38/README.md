# xz3 r38 rebuild (2026-12-15): next zq3 candidate 8a8770b9

**Superseded on 2026-12-16** by the [r39 rebuild](../xz3-20261216-r39/README.md)
(`9cd7f951…`, source `1a9c605b`; task y35). zq3-r38 ran this candidate
([record](../../../../../docs/lab/results/20261216-zq3-r38/README.md)):
T1-T4 and T8 passed, T7 failed on its pod harness (R38-1), and T9 came out
`inconsistent` because an ALL-scope recall waited for the blocked m0
(R38-3). w35's fence of a silent observer and x35's lease summary needed a
new daemon, so r39 rebuilt only the daemon and reused this candidate's
kernel and exporter byte for byte. The tooling now refuses this manifest as
superseded, and `FD_ATTR` holds `9cd7f951…` instead. The text below is the
record as written before zq3-r38 ran, with the c35 follow-up.

**Candidate manifest
`8a8770b9d92cc9a6566a516c1b9b32d89e238f37dfa2a999f97bb50979491f8d`**
(194 files), at `/home/paul/tmp/claude/hfs-xz3-20261215-r38/package`
(task 735). Source checkout and repository baseline: **main
`43fbbcf56229a186ce101d5f90100ea49ffff5d9`** (after the z25 merge and
the lib9p owned-inputs repin), with no `inputs/repository-changes.patch`
and no unmerged branch. Previous candidate: r35
[`9d4d5af8`](../xz3-20261214-r35/README.md), which zq3-r35, zq3-r36 and
zq3-r37 ran: zq3-r36 set the high-water mark (T1-T4, T6, T8-T10; T11
vacuous; T7 unrun for budget), and zq3-r37 stopped at T1 on a guest
`EAGAIN` with no host claim (R37-1, cause unproven,
[record](../../../../../docs/lab/results/20261215-zq3-r37/README.md)).

**The guest kernel and the CGO daemon have new bytes.** This is the r31
method: the kernel was rebuilt from a fresh prepared tree, the daemon
and, outside the package, the window artifacts were rebuilt, and the
native exporter is reused byte for byte. **Build and offline admission
only:** nothing ran on f3, Rocky or any VM, and no SSH was used.
Nothing has been installed, booted or run; the next zq3 fill qualifies
this candidate.

| Part | sha256 | Since r35 `9d4d5af8` |
|---|---|---|
| Guest kernel `linux/bzImage` (6.1.190-hfs-xz3) | `067fae10a7dda373fdcdcc26860390e2f0ca41bde090ca3327f64e490eb38a48` | a25's config (BPF, cgroup BPF, cgroup devices) and z25's patches 0003 and 0004 (r35: the r31 `c95c5de8…`) |
| `linux/vmlinux` (GNU build ID `04b09fb2d1029a0c84fc3111583c91dcdda3712d`) | `8508207c5a77e8a5d1517feb439213dd72573b7ba424e926118703c1fb1648b4` | r31/r35 build ID `feefd6ba…` |
| `linux/System.map` | `43454b69c4e5239c38cbf79712acf53ec4f2513d4d9da7ffd3c3452b46de4964` | changed |
| `linux/Module.symvers` | `8c20c79dd064e115a39b6a75bdfaa0699350300c4dadf8b580101f5ed8eb326b` | 7,394 exports (r35: 7,303): 91 are new, none was removed, and 4,626 CRCs changed with the config |
| `linux/config` | `799539e5867beee8c9b088339f53f1d7802fcbd7d876fcc213f6dbd1c622e6f4` | changed (r31 to r35: `1a4d2db1…`). All five modules have new bytes (`virtio_net` build ID `4d306080…`). `modules.builtin.modinfo` changed too. `modules.order` and `modules.builtin` are the same |
| CGO daemon `freebsd/hfs-controlled-runtime` (GNU build ID `47da2993398c7c021df313a3ac64bd7f06eb4585`, 12,256,872 bytes) | `8c936d1e549489dfeac92572daf7117625b101b7630386d80a969bab1a4f5be2` | rebuilt twice from `43fbbcf5` (r35: `dd18f811…`) |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte, with all 88 native files |
| Window test `controlledruntime.test` | `9fdfc4879c2345badbc9e7c8f215af25478b9bbfc81ae9a968e4e844a8459fe2` | rebuilt (r35 `9f9d5160…`) |
| Window helper `fdescfs-namespace` | `ec321122cef30968c6682ce27e8392247779948880c0d90d82216d880de8ac24` | DWARF only. Stripped, it is `7872b1b4…`, the same as r35's |

## What changed in package content since `5ecabfd8`

- **Guest kernel config (a25).** The fragment `kernel.config` now sets
  `CONFIG_BPF_SYSCALL=y`, `CONFIG_CGROUP_BPF=y` and
  `CONFIG_CGROUP_DEVICE=y`, so crun can load its cgroup v2 device
  program for T7's `podman run`. `kernel.py`'s `POD_REQUIRED` now lists
  `BPF_SYSCALL` and `CGROUP_BPF`, so it refuses the r31 config that
  r35 to r37 used.
- **Guest patches 0003 and 0004 (z25, R37-1/R34-1).** Every silent
  `-EAGAIN` exit now prints an eagain-exit kernel line, with one rate
  limit per site. Syscall sites and `-internal` sites are told apart by
  origin. The view stamp and the inode registration wait for a recall.
  The cause of R34-1 and R37-1 is still unproven: this candidate adds
  the evidence and does not claim a fix. Patches 0001, 0002 and 0005 and
  `series` are reused, and `source.json` changed with the patch digests.
- **Daemon.** Main has 10 merges since `5ecabfd8` that change Go code
  the daemon links. `git diff --name-only 5ecabfd8 43fbbcf5`, limited to
  the package directories in its `go list -deps` and with tests
  excluded, gives 38 Go files (plus `internal/guestbridge/README.md`):
  - e25 (the 225 follow-ups: one `payload_index` order,
    `pendingHolder` stops at the first holder, `HSt` dropped) in
    `internal/controlledvalidation`;
  - the R10/R11 wiring, all off by default: wy4, f25, i25, xy4, v25,
    x25, y25, 135 and d25 in `internal/normalnode`,
    `internal/replication/{authz,origin,sequencer}`, `internal/transport`
    and `internal/daemoncli`. g25's `internal/replication/allorigin`
    adapter is not linked.

  Through `internal/daemoncli`, the daemon now links `internal/normalnode`,
  `internal/transport`, `internal/replication/{authz,memory,origin,sequencer,verify}`,
  `internal/cluster`, `internal/secevent`, `internal/compat` and
  `internal/journal/emergency`, which r35 did not link. That wiring is
  off by default, and the zq3 spec does not turn it on.
- **Not changed, so reused:** `go.mod`/`go.sum`, every owned lib9p
  input (`lib9p/owned-inputs.json` only repinned two linux9p
  `controlled` harness files), `daemon.py`, `daemon_cgo.py`,
  `native_guard.py` and `tools/lab/fdescfs-namespace.c`. So the exporter
  and its three f3 proof records are r29's, copied byte for byte.
- The probe `internal/controlledruntime/probe/installed.py` did not
  change, so `observer_key.py`'s `PROBE_SHA256` pin stays.

## Guest kernel

- `prepare.py` started a fresh tree from the cached pinned archive
  (`/home/paul/tmp/claude/linux-pinned.tar.gz`, `4f3c00db…`, as
  `source.json` pins). Then came two `kernel.py` builds at the same O
  path, each under a 4G user scope with `-j2`, from the clean worktree
  at `43fbbcf5`. The first tree was moved aside before the repeat.
- **No stage hit a bound and no build needed a resume.** `vmlinux` took
  647 s and 671 s (`steps.tsv` in the run root).
- `compare_kernel.py`: "actual clean full kernel, bzImage, all
  modules/config/symvers and ABI byte-identical; unbooted". Both
  `build.json` are `802b81a1…`
  ([kernel-clean-repro.json](kernel-clean-repro.json), which equals the
  packaged `linux/clean-repro.json`).
- `abi.py collect` returned rc 0 on both packages.
- `check_abi_mismatch.py` refused the module release, CRC and config
  mismatch controls.
- **Kernel config facts** (from `linux/config`): `CONFIG_BPF_SYSCALL`,
  `CONFIG_CGROUP_BPF` and `CONFIG_CGROUP_DEVICE` are set. `CONFIG_SWAP`
  is unset, on purpose: T7's fixture takes its swapless branch.
  `CONFIG_NO_HZ_IDLE` and `CONFIG_HIGH_RES_TIMERS` are set, as since r31.
  `CONFIG_KPROBES` is still unset. Every symbol in `kernel.py`'s
  `POD_REQUIRED`, `TICK_REQUIRED` and `REQUIRED` is set; `configure`
  checks them, and they were checked again against the packaged config.
  Against r35's `linux/config`, the only change is 10 added options:
  - the nine that a25 predicted from a local `olddefconfig`:
    `BPF_SYSCALL`, `CGROUP_BPF`, `CGROUP_DEVICE`, `BPF_EVENTS`,
    `BPF_UNPRIV_DEFAULT_OFF`, `NET_SOCK_MSG`, `PAGE_POOL`,
    `SOCK_CGROUP_DATA` and `TASKS_TRACE_RCU`;
  - the hidden `TASKS_RCU_GENERIC`, which `TASKS_TRACE_RCU` selects.

  No option was removed.

## CGO daemon and window artifacts

- **Toolchain.** clang, `ld.lld`, go1.27.4 and the wrapper `freebsd-cc`
  are unchanged since r35 (`toolchain.sha256` equal). The sysroot
  capture is still `c16fdc1c…`. The module cache was seeded from r35's,
  and nothing was downloaded.
- **Daemon (`daemon.py`, r29 method).** `--prepare` and two forced
  builds from the clean worktree at `43fbbcf5` (1, 34 and 44 s, in 6G
  scopes) gave the same bytes (`8c936d1e…`).
- **Window artifacts (`build-fdescfs-window-artifacts.sh` from
  `43fbbcf5`, recipe `7c4ab28f…`, before its default moved).** Two runs
  gave the same bytes, and the cross-built daemon is `8c936d1e…`. The
  recipe verified the captured sysroot and ended with exit 0.

## Assembly and controls

- `stage-package.py` (the r31 method, with r35 `9d4d5af8` as the
  previous candidate) and [reuse.json](reuse.json):
  - 26 Linux inputs were reused byte for byte, each checked against its
    current source: patches 0001, 0002 and 0005 with `series`, and the
    notices;
  - 88 native files were reused, and the 11 owned native sources are
    unchanged in the repository;
  - 8 rebuilt files are identical to r35's: the four Go licences,
    `linux/abi-negative.json`, `kernel.release`, `modules.order` and
    `modules.builtin`. 21 rebuilt files changed.
- Against `9d4d5af8`, 29 manifest files changed. None was added or
  removed. The changed files are the 21 above plus
  `evidence/actual-builder-bindings.json`,
  `evidence/daemon-clean-repro.json`, `inputs/repository-source.json`,
  `installation-proposal.json` and four `inputs/admission-recipes/`
  copies (`README.md`, `kernel.config`, `kernel.py`, `test_artifacts.py`).
- `assemble.py` admitted `8a8770b9…`, and the independent `admit.py`
  passed (`container_verified`, `full_components_verified`, not booted
  or installed).
- `check_candidate.py` refused all 26 mutations, each for the expected
  reason. Its CGO0 control is a real `CGO_ENABLED=0` FreeBSD build of
  `cmd/hfs-controlled-runtime` from `43fbbcf5` (`66b62324…`, go1.27.4,
  `-trimpath`).

## Guest suites and gaps

- **Guest harness suites on the r38 tree.** Each suite ran in a 6G user
  scope under the shared harness lock, from the clean worktree at
  `43fbbcf5`, on the fresh r38 prepared tree. `view`, `view-pressure`,
  `capture`, `requests`, `dirty` and `controlled` exited 0 (8, 11, 6, 3,
  3 and 35 s).
- **`object-check` failed once on a harness race, then passed on one
  retry.** The first `object-check` exited 1 after 16 s.
  `linux9p/build.py`'s budget walk `tree_bytes()` lists the run root
  with `rglob` and then calls `lstat` on each path. Between the two,
  make removed its temporary `object-check/.config.swp`, so the walk
  raised `FileNotFoundError` during `defconfig`. `controlled-provider`
  reads its kernel headers from `object-check`, so it then failed on a
  missing `fs/9p/.hfs_session.o.cmd`. Neither failure involves the
  candidate's bytes. Both outputs are kept under `failed-attempt-1/` in
  the run root. One retry with the same commands, caps and lock
  (`suites-retry.sh`) passed: `object-check` in 74 s and
  `controlled-provider` in 21 s. The race in `tree_bytes()` is still
  there and is not fixed in this change.
- **`controlled_received --scenario both` FAILED (exit 1) on its first
  and only run.** It ran as one copy, for 4,413 s, in a 6G scope under
  the shared harness lock. The start rule held: the 1-minute load was
  3.83 and 2.19 on two readings 60 s apart (19:35 and 19:36Z), 22.5 GiB
  was available, and no other `go test` was running at its start or end.
  The tools/lab unit tests ran beside it for about its first 10 minutes.
  - 32 of its 33 scenarios passed, and 64 Go tests passed.
  - Scenario `et4` failed in one test,
    `TestControlledReceivedActualEt4InodeSites`. The z25 assertion at
    `et4_test.inc:685` failed:
    `!inode&&!z25_inode_unbound&&jiffies-start<1000`.
  - The LOOKUP before it returned the expected `-EAGAIN`, and its
    `eagain-exit op=inode site=inode-register-unbound` line was printed.
    So the failing clause is most likely the 1000 ms bound on that
    LOOKUP (in this harness, jiffies are milliseconds). That is
    unproven: the assertion does not say which clause failed.
  - The test is new in z25 and exercises the guest source this candidate
    is built from. So until it is explained, this suite does not qualify
    the candidate, and the next fill must not be called ready on it.
  - Following the brief, the suite was not rerun. Its outputs are under
    `suites/cr-both/` in the run root, and the retained C6 fixture
    resources are at `/tmp/hfs04kernel-18xnbd2b/hfs-c6-164317722`.
- **Repository pins:** the r38 pin commit admits this candidate. It
  moves retained9p `controller.py`/`rocky_kernel.py` `ADMITTED` and
  `FD_ATTR`, and `9d4d5af8` joins `SUPERSEDED` in both. It also moves the
  window `pins.json`, `build-record.json` and the recipe default
  `CANDIDATE`, their tests, and the run-plan rows. `argv.py`'s exporter
  pin, the probe pin and the runtime spec did not move.
- **Not yet run anywhere:** the kernel `04b09fb2…` has never booted, so
  its eagain-exit line and its pod config have not been seen in a guest.
  The daemon `8c936d1e…` has never run on f3 and still needs the f3
  observer check. The exporter ran in zq3-r29 to zq3-r37. The next zq3
  fill qualifies this candidate.

## Follow-up c35 (2026-12-15/16): the et4 failure was its 1000 ms bound

Task c35 explained the `controlled_received --scenario both` failure
above. All runs below are on this run's prepared tree
(`linux-source`), from the c35 worktree, under the shared harness lock in
a 6G user scope. Their outputs are under `c35/` in the run root.

- **Cause: the time clause, not a kernel or harness defect.** In
  `et4_test.inc` the assertion is now three named asserts, and the step
  prints `et4 z25 unbound LOOKUP: -EAGAIN after N ms`. The time span holds
  the real host LOOKUP through the `-race` Producer.
  - Unloaded, `TestControlledReceivedActualEt4InodeSites` alone took 378
    to 417 ms (four runs, 1-minute load 1.0 to 2.0). The 1000 ms bound was
    only 2.5 times that.
  - With 8 busy loops on the 8 CPUs (load 9.75, one run), it took
    1,812 ms and failed only `assert(elapsed<1000)`. The inode and one-shot
    asserts before it held. Further synthetic-load runs were dropped on the
    user's instruction that day, and the two that had started were stopped
    without a result (`load8-2`, `load8-3`).
  - The other two clauses follow from the r38 output anyway. The LOOKUP
    returned `-EAGAIN`, and `hfs_lookup_once` hands back a NULL inode on any
    error. The `inode-register-unbound` line needs an UNBOUND view at
    registration, and et4's `iget5_locked` leaves the view UNBOUND only
    when it consumes the one shot.
- **Fix (commit `202c245b`).** The bound is now
  `HFS_VIEW_ENTER_WAIT_MS/3` (10 s of the 30 s recall wait). That keeps the
  meaning, "fails at once, not after the recall wait": an UNBOUND view
  returns `-EAGAIN` before `hfs_view_enter_until`. No guest patch changed.
- **Pins.** `et4_test.inc` has no owned-input pin
  (`lib9p/owned-inputs.json` pins only two `linux9p/tests/controlled`
  files) and no other pin. The candidate package does not contain it: no
  `manifest.json` path is under `linux9p/tests`. **The candidate stays
  `8a8770b9…`** and does not need reassembly. The artifacts unittest
  passed (66 tests).
- **et4 after the fix, unloaded.** `TestControlledReceivedActualEt4InodeSites`
  passed twice (332 and 368 ms; load 0.68 and 1.03). The full `et4`
  scenario passed, 8 tests in 331 s (load 0.73, no other `go test`).
- **The first `controlled_received --scenario both` rerun is invalid.**
  It started at 2026-12-15T21:20:48Z, with load readings 2.36 and 1.42 and
  no other `go test`. **The laptop was suspended from 22:08Z to
  2026-12-16T05:18Z** during it. 31 of its 33 scenarios had passed,
  including `et4` (the inode step passed in 51 s), which ended at
  22:08:11Z, right at the suspend. The 3 h `timeout` fired after the
  resume (rc 143 at 05:31Z) during `live-bound`; `process-families` did
  not run. The `go test` that `live-bound` had just started outlived its
  runner and was stopped with SIGTERM. Because it spans a suspend, the run
  counts for nothing. Its outputs are kept as `c35/cr-both-suspended`.
- **Clean rerun, killed:** started 2026-12-16 at 05:31Z under the same
  rule (load below 4 on two readings 60 s apart, no other `go test`). It
  died at about 06:00Z when the Claude Code session that ran it exited,
  before it finished. It counts for nothing; its outputs are kept as
  `c35/cr-both-sessionexit`.
- **Clean rerun `cr-both-2`: passed.** The orchestrator restarted it
  detached (`setsid nohup c35/cr-run.sh cr-both-2`) under the same rule:
  readings 0.80 and 0.61 at 06:21:45Z and 06:22:45Z, MemAvailable 30.3 GB,
  no other `go test`. It ended at 07:12:08Z with **rc 0 after 2,963 s;
  all 33 scenarios passed** (`receipt.json` written, every stage exit 0),
  `et4`'s `TestControlledReceivedActualEt4InodeSites` in 28.5 s. Load at
  the end was 2.39. No laptop suspend fell inside it. Outputs:
  `c35/cr-both-2/`, `c35/cr-both-2.{before,after,stdout,stderr}`.
- **Not done here** (done later by task 845, below): a loaded run of the fixed test. Only `load8-1` ran under
  load, before the fix. Loaded runs were stopped on this laptop on
  2026-12-15 (the user's request through another session) and are to run
  on rocky.lan only; setting up the harness there was not worth it for a
  check the review called non-blocking. Gap: the 10 s bound is unexercised
  under synthetic load.
- **Loaded run, task 845 (2026-12-16, rocky.lan): passed at 827 ms.**
  This closes the gap above. One run of
  `TestControlledReceivedActualEt4InodeSites` (`--scenario et4 --run`) under
  load4 (4 busy loops on rocky.lan's 4 CPUs) passed: **`et4 z25 unbound
  LOOKUP: -EAGAIN after 827 ms`**, against the 10,000 ms bound (8.3 % of it),
  test 72.1 s, rc 0, 1-minute load 3.90 at the start and 5.05 at the end.
  The unloaded baseline on the same host was 509 ms (test 49.4 s). Setup:
  - Host tree: a `git archive` of main `3e4a49f8` (it contains the c35 fix).
    Source: `fs/9p`, `net/9p` and `include/net/9p` of the r39 candidate's
    prepared tree (`hfs-xz3-20261216-r39/linux-source`, the tree of the
    current candidate `9cd7f951…`). The test reads only `fs/9p` and
    `net/9p`.
  - The elapsed line reaches the Go log only on a failure. The timed runs
    therefore froze a diagnostic copy of `host_test.go.txt` that also
    logs that line after `INODE_SITES` (`845DIAG`, as c35 did with
    `C35DIAG`). No other change; `et4_test.inc` and the guest are as on
    main.
  - **The C compiler is clang 22, not gcc.** Rocky's gcc 11 has no
    `libasan`/`libubsan` runtime, and adding it needs `dnf`, which the task
    may not run. A `cc` wrapper runs `clang "$@" -Wno-error`. clang's 19
    extra warnings (gcc-only `-fwhole-program` and `externally_visible`,
    and empty `while` bodies in `at4_test.inc`) do not change the code.
    The sanitizers and every other flag are unchanged.
  - The run used a 6G user scope with no swap, `timeout`, and Go caches in
    the run directory. The harness pinned CPUs 1-2, which were 99-100 % busy.
  - **One loaded attempt counts for nothing.** `load4-1`, with the harness
    at `nice 10` like c35's, failed before the test step: the consumer's
    clang build hit `build.py`'s 120 s compile timeout. `load4-2` ran
    the harness at `nice 0` and the load at `nice 0`.
  - Both load scopes ended before their `timeout` (10 and 15 min), a few
    seconds after the et4 run ended; the cause was not found. For
    `load4-2`, all four loops still ran 3 s after the test ended
    (20:54:12Z). Load ran only on rocky.lan, and every load process was
    confirmed gone afterwards. Rocky was not rebooted or changed (boot
    `c8b44230…`, f3 bhyve PID 60974 before and after).
  - Outputs stay on rocky.lan in `/var/tmp/hfs-c35-loaded-20261216T2037Z/`
    (`budget/{idle-1,idle-2,idle-diag,load4-1,load4-2}`, `runs.tsv`,
    `et4-run.sh`, `load.sh`, `ccbin/cc`, `diag-host/`). The harness
    temporaries of all five runs are in rocky.lan's `/tmp/hfs04kernel-*`
    (listed in `budget/owned-temporaries.json`). They include the failed
    fixtures of `idle-1` (missing libasan) and `load4-1`.
- **What the time check proves (review round 1 note).** The comment on
  `et4_test.inc:697` says "no recall wait was entered"; the check
  (`elapsed < HFS_VIEW_ENTER_WAIT_MS/3`) proves only that the call did not
  wait out the 30 s recall bound (a wait woken early would also pass). The
  file is left byte for byte as it ran in `cr-both-2`; the comment is
  corrected the next time the file's pin moves.
