# zq3-r35 pre-mortem (task 325, 2026-12-14)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Read-only analysis at `main` `0a34ed4e`. No host was contacted, no repo file
changed, no `stdout.log`, `operator/` or key file read. Private input used:
only r34's token-free `RUN-LOG.md`. Model `claude-fable-5-2`.

Paths are relative to `/home/paul/git/homelabfs`. "Sheet" is
`docs/lab/results/20261213-zq3-r34-filled-plan/run-sheet.md`. "0003/0004/0005"
are the guest patches under `tools/integration/linux9p/patches/`; their line
numbers are patch-file lines.

## Bottom line

- **Everything after T4 is a first exposure.** T6 ran once (r28) and failed.
  T7, T9, T10, T11 and T8 have never run with the real daemon (sheet 5167,
  5219, 5308-5316). T3 and T4 have never run on candidate `349e7ec8…` or in
  live family mode.
- **Base rate (fact):** T1 needed r14 to r27, T2 failed its first run (r29),
  T6 failed its first run (r28). Only T3 and T4 passed on first exposure.
- **My estimate (guess):** r35 reaching a passed T11 is unlikely, well under
  one in four, even if R34-1 is fixed. A realistic target for r35 is "the
  high-water mark moves past T4".
- **Two findings are cheap to settle before the window and would otherwise
  cost a window each:** PM-2 (T7 cannot pass on the test kernel as built, if
  one kernel fact holds) and PM-3 (T7's SELinux access was never checked
  against Rocky's policy).
- **T5 stays deferred**, so a perfect r35 still leaves zq3 incomplete.

## Ranked failure modes

### PM-1: the R34-1 `EAGAIN` is not release-specific and can hit any later test

- **class:** product (provisional, as in the r34 record).
- **where:** `tools/lab/retained9p/guest.py:698` or `:782`; guest bridge
  `hfs_mmap_begin` (0004, about 8226-8260) and `hfs_call_admit_locked`
  (0003:3471-3496).
- **mechanism, facts:**
  - Two calls can raise `BlockingIOError … 'sync'`. One is
    `os.unlink("sync", dir_fd=leaf)` (`guest.py:782`). The other is
    `os.stat("sync", dir_fd=leaf)` in `Retention.inventory`
    (`guest.py:698`), called from `authenticate` before the record is
    consumed. The leaf itself is named `zq3-zq3-r34-sync`, so it is not the
    leaf. `sync` is the second payload name in both loops.
  - The `stat` is not wrapped in `Probe.call`, so it emits no `invoke` or
    `reply` event. The r34 record assumes the unlink and therefore a partly
    released leaf. That is not established.
  - **Token-free discriminator:** `release/transport.json` has
    `stdout_events`. From `guest.py`'s event order I count 12 events if the
    `stat` failed (8 admission, 2 `open-leaf`, failure, terminal) and 18 if
    the unlink of `sync` failed. Nobody needs `stdout.log` for this.
  - Every VFS operation enters through the same `hfs_begin` →
    `hfs_mmap_begin`. The re4/1h4/qe4 BLOCKED retry is per operation kind
    (observation against mutation), not per case against release. A
    mutation takes no lease, so it never meets the BLOCKED retry at all
    (`hfs_mmap_observe`, 0004 about 8118-8130). The r34 guess "the release
    path lacks the retry the case path has" does not match the code.
  - Every logged give-up (retry cap, no retirement progress, charge
    failure) prints a line. r34's guest log had none. The bridge has silent
    `EAGAIN` exits: "A RETIRED_ID or local -EAGAIN is returned at once"
    (0004 about 8228), the allocation fence held by an earmarked owner
    (0003:3489-3492, immediate for a caller holding VFS locks), and a host
    CALL or TERMINAL result with code `WouldBlock`, which `hfs_result_code`
    maps to `-EAGAIN` without a line (0003:2387, 3043-3112).
  - The failure came about 0.1 s after recall `909555ea…` completed
    (06:50:53.55Z + 5.63 s against dispatch + 28.27 s). The call waited for
    the view to become LIVE and then failed at once, with no back-off.
- **mechanism, guesses:**
  - The failing call is more likely the `stat` (an observation, which is
    where the silent `RETIRED_ID`/local exit sits) than the unlink.
  - Live family mode (tx4/1x4 retirement) is involved: it is new since r33,
    and r34's was the first T2 release ever run in it.
- **evidence:** r34 record (R34-1); `guest.py`; patches as cited;
  `tools/lab/guest-lock-probe.py` and `retained9p/pod_workload.py` have no
  `EAGAIN` retry outside lock conflicts.
- **likelihood and impact:** high if unfixed. r34 saw one failure in about
  115 hfs syscalls in live mode (n = 1, rough). T3 to T11 issue several
  hundred more. Impact: the matrix stops wherever it hits. In T6 an `EAGAIN`
  on a lock call reads as a lock conflict (`check-lock-report.py:39`), so it
  could also give a wrong T6 verdict instead of a stop.
- **covered?** 225 covers root cause and evidence visibility. Not covered:
  the points below.
- **suggested fix and test:**
  - Tell 225 about the `stat`/unlink ambiguity and the `stdout_events`
    discriminator.
  - Fix in the product path. A retry in `guest.py` alone would leave T6 and
    T7 exposed, and would hide a POSIX violation (`unlink` and `stat` must
    not return `EAGAIN`).
  - Test: a guest-side test that drives an observation and a mutation
    across a completing recall in live family mode and requires no `EAGAIN`
    at user space; plus a rate-limited line on every silent exit.
  - Wrap `Retention.inventory`'s `stat`/`fstat`/`listdir` in `Probe.call`.

### PM-2: T7 reads `memory.swap.max`, which the test kernel very likely does not have

- **class:** harness (fixture against candidate kernel config).
- **where:** `tools/lab/retained9p/pod_fixture.py:701, 782, 918`;
  `tools/integration/artifacts/kernel.py:25-30, 252-256`;
  `tools/integration/artifacts/kernel.config`. Sheet Phase 10 block 8.
- **mechanism, facts:**
  - The kernel is `allnoconfig` + the 166-line fragment + `olddefconfig`.
    The fragment has no `CONFIG_SWAP`, and `POD_REQUIRED` does not list it.
  - `podman run` passes `--memory-swap=268435456`. `cgroup_limits` then
    opens `…/memory.swap.max` with a plain `open()`, and
    `check_environment` requires the value `"0"`.
- **mechanism, from kernel knowledge, not verified here:** `allnoconfig`
  leaves `CONFIG_SWAP` off, and Linux 6.1 registers the `memory.swap.*`
  files only under `CONFIG_SWAP`. The file is then absent, `open()` raises
  `FileNotFoundError` in `observe`, and T7 cannot pass.
- **second guess, same root:** `CONFIG_BPF_SYSCALL` and `CONFIG_CGROUP_BPF`
  are also absent. On cgroup v2 crun and systemd set device rules through
  eBPF. Whether they tolerate its absence for a rootful container I did not
  verify. **Later (a25, 2026-12-15):** the zq3-r37 fill review (D2) expects
  T7 to fail at w0's start for this reason; a25 sets
  `CONFIG_BPF_SYSCALL=y`, `CONFIG_CGROUP_BPF=y` and `CONFIG_CGROUP_DEVICE=y`
  in `kernel.config` (`CONFIG_SWAP` stays off, the 425 fixture branch) and
  requires the first two in `POD_REQUIRED`. Effective only with a rebuilt
  candidate ([run plan](zq3-run-plan.md#t7-cgroup-v2-device-rules-need-cgroup-bpf-a25-zq3-r37-review-d2)).
- **evidence:** code as cited. "T7 has never run for real" (sheet 5219).
  The fixture's tests use a fake host (`test_pod_fixture.py:85, 936`).
- **likelihood and impact:** near certain if the kernel fact holds. T7
  fails. The sheet does not make T9 depend on T7, but a T7 that dies in
  `observe` leaves two containers waiting on their stdin barrier with m0
  bound, which may disturb T10's `Leases` 0 condition (guess).
- **covered?** No. **NEW TASK.**
- **suggested fix and test:**
  - First, one line, no host: `grep -E 'CONFIG_(SWAP|BPF_SYSCALL|CGROUP_BPF)'`
    on the candidate package's `config` (I did not read the package).
  - Preferred fix: change the fixture, which keeps the candidate. Drop
    `--memory-swap`, and accept a missing `memory.swap.max` only when
    `/proc/swaps` is empty. `pod_fixture.py` is pinned and staged, so the
    fill re-pins it.
  - Alternative: `CONFIG_SWAP=y` in `kernel.config` and `POD_REQUIRED`.
    That is a new kernel and a new candidate.
  - Test: boot the candidate `bzImage` in QEMU as 1y4 did
    (`tools/integration/linux9p/README.md` about 5652), mount cgroup2, make
    a child cgroup and list its `memory.*` files.

### PM-3: `container_t` access to the 9p label was never checked against Rocky's policy

- **class:** harness/procedure (an unknown the plan itself names).
- **where:** `docs/lab/zq3-run-plan.md:855, 1381-1384`;
  `pod_fixture.py:691-715` (no `:z`, no `label=disable`,
  `label=level:s0:c731,c914`); `bootstrap_remote.py:36-40` (no `context=`
  mount option).
- **mechanism, facts:** the mounts have no `security.selinux` xattr support
  and take their label from the policy's `genfscon 9p` rule. The plan says
  that was "checked only against the workstation's Fedora targeted policy,
  not Rocky's". The sheet makes any denial a T7 failure, never relabelled.
- **guess:** on EL9 the label is `nfs_t`, and `container_t` may use it only
  with `virt_use_nfs` on. I could not confirm this (no `seinfo` here).
- **likelihood and impact:** unknown, plausibly high. T7 fails.
- **covered?** No. **NEW TASK.**
- **suggested fix and test:** read-only on the running stock Rocky, no
  window needed: `seinfo --genfscon=9p`, `sesearch -A -s container_t -t
  <that type> -c file -c dir`, `getsebool virt_use_nfs`. If it denies, Paul
  decides between a `context=` mount option (changes the mount tuple
  `guest.py` admits) and a recorded "unsupported" for T7. Also add
  `ls -Zd $G/m0` to Phase 9 as evidence.

### PM-4: the guard budget can stop T9 on an ordinary run

- **class:** harness/procedure.
- **where:** sheet 4658-4686 (budget table); `tools/lab/runtime-guard.py:78`
  (`max_seconds` 3600); `controller.py:350` (`RUN_WINDOW` 3600).
- **mechanism, facts:** T9 may start no later than launch + 2310 s. The
  sheet says "the worst cases do not all fit" and "there is no measured
  timeline past T4". In r34, T2 started at launch + 635 s; about 70 s
  passed between cases and an operator slip cost another minute.
- **estimate (guess, from r28/r30/r34 durations):** T6 starts near
  + 1450 s, T7 near + 1750 s. T7 may take up to 615 s, so T9 starts between
  about + 2100 and + 2365 s. The margin is from about 200 s down to none.
  One `retainwait` retry, a slow T1 or one slip turns it into STOP.
- **likelihood and impact:** medium. T9, T10 and T11 are then unrun with no
  defect found, and the window is spent.
- **covered?** z15 would save T1's roughly 430 s, but see PM-9: it will
  probably not apply to r35. Otherwise no. **NEW TASK.**
- **suggested fix and test:** before the fill, rebuild the budget table
  from measured times and decide one of: raise the guard and `RUN_WINDOW`
  (be4 kept 3600 s, so this is Paul's call), or run T9 to T11 before T7.
  Test: `guard-budget.py` on a synthetic journal with the measured times.

### PM-5: no Phase 10 line after T4 is dry-run before the window

- **class:** harness (the R30-1 class).
- **where:** sheet blocks 7 to 12; `tools/lab/fill-helper-pins.py` (only
  SHA256 pins, and a dry run of `p10-requests.py` alone); fill README
  "Checks".
- **mechanism, facts:** the fill's checks cover Phase 0 to 5 helpers and
  `p10-requests.py`. Never run on a real host and not dry-run at fill time:
  the T6/T8 one-liner in its 9r4 form (sheet 5167), `gbudget T6/T7/T9/T10/T8`,
  `correlate.py command` for ARM and RESTART with `p10-argv.py`, the
  three-argument `obs`, `pgrant`/`pneed t9-armed`, `correlate.py lost-reply`
  and `k04`, `host_snapshot.py` on f3's python3.12. A wrong path, run ID or
  step name first shows inside the window. An unclear ARM makes T9
  uncertain and T10, T11 and T8 unrun; an interrupted T6 line stops the
  whole matrix and may never be rerun.
- **evidence:** R30-1 (a stale pin first seen in Phase 8).
- **likelihood and impact:** medium; six never-run line groups. Each
  failure ends the matrix at that step.
- **covered?** Not by 025 (dispatch and phase probe only). **NEW TASK.**
- **suggested fix and test:** a Phase 0 "Phase 10 dry run" on synthetic
  state with stub `rocky`/`f3` functions; see the rehearsal section.

### PM-6: T6 is the second real run of the lock probe and the first after its fixes

- **class:** product, with a harness part (PM-5).
- **where:** `tools/lab/guest-lock-probe.py`; guest slot accounting (8r4,
  kt4/et4, at4), daemon jt4; r28 README, R28-1.
- **mechanism, facts:** r28's T6 blocked m0 at 501 of 512 ordinary-lane
  slots; T1 and T3 leftovers contributed. 8r4, kt4/et4, at4 and jt4 were
  verified by a harness replay that "leaves out the dcache, the cookie,
  `hfs_flush`'s DESCRIPTION_CLOSE, leases and separate processes", and the
  record says its numbers "do not predict a real T6 run".
- **likelihood and impact:** medium. A block or a crash gives `rc=20`,
  which stops T7 to T11.
- **covered?** No open task; the fixes are merged and untested on f3.
- **suggested fix and test:** nothing cheap beyond PM-5. In the run, record
  lane usage (`retired under charge pressure` lines) after T4 and after T6.

### PM-7: T10 may be unrun by design, and then T11 is unrun

- **class:** product/design.
- **where:** sheet 5297-5312; `correlate.py command --operation restart`.
- **mechanism, facts:** RESTART is refused unless the post-quiesce OBSERVE
  shows `Leases` and `Reservations` 0. T9 blocks m0 on purpose.
  VIEW_RELEASE and VIEW_RETIRE are exempt on a blocked session
  (`hfs_after_block_operation`, patch 0002; dh4 added DRAIN_WRITE and
  GAP_RESOLVE to that list), but the quiesce's releases run on the view
  cleanup worker (`hfs_mmap_cleanup`, patch 0004), which returns early once
  `control->error` is set. A blocked m0's VIEW_WAIT is not exempt and
  fails, which sets it, so a lease held at block time is expected to stay
  (task 925 corrected this line; it first said only DRAIN_WRITE and
  GAP_RESOLVE were exempt). The sheet says "Whether T10 gets that far is
  uncertain"; r26's blocked m0 held 1 lease and 4 tickets ("its view
  worker stopped with a lease still held", at T1's failure OBSERVE, with
  no quiesce). T11 runs only after a FENCED T10.
- **guess:** in T9 the block comes about 30 s after the dropped reply, long
  after the walk's observation leases were released, so `Leases` 0 is
  likely. PM-2's leftover containers could change that.
- **likelihood and impact:** low to medium. T10 and T11 unrun.
- **covered?** No. **NEW TASK** (small).
- **suggested fix and test:** extend
  `internal/controlledruntime/lifecycle_lostreply_test.go` to assert
  `Leases` and `Reservations` 0 after lost reply, block and quiesce, for a
  session that held a lease when it blocked. Decide now what the run does
  if they are not 0.

### PM-8: the daemon's guest phase probe still uses a 2 s × 2 SSH keepalive

- **class:** product (daemon), same family as R31-1 and R33-1.
- **where:** `internal/controlledruntime/guest_observer.go:426`;
  `probe_retry.go:13-56`.
- **mechanism, facts:** y15 changed only `controller.py` (10 s × 6). The
  daemon's probe keeps `ServerAliveInterval=2`, `ServerAliveCountMax=2`
  inside a 10 s bound, with one retry (cy4). A VIEW_ACK's probes share one
  10 s context and retry only if at least 5.2 s remain. A second failure
  fences guest admission for good (R31-1's outcome). R33-1's guest pause
  was never explained (load 3.4, `events_unbound` kworkers at 16-20 %).
- **consequence (reasoning):** for a guest pause of about 4 to 10 s the
  keepalive kills a probe that would otherwise finish inside its bound, and
  leaves too little time for the retry.
- **evidence:** r34 had `probe_retries` 0, so no such pause met a probe.
- **likelihood and impact:** low to medium per run; total stop (fence).
- **covered?** No (by4/cy4 are done; 025 cannot reproduce a pause).
  **NEW TASK.**
- **suggested fix and test:** let the 10 s context be the only bound (for
  example interval 5, count 3), with a unit test on `execProbe`'s argv and a
  fake-ssh test that pauses 6 s. It is a daemon change, so bundle it with
  PM-1's candidate if that needs one.

### PM-9: the R34-1 fix forces a new candidate or probe, so resume and delta review will not apply

- **class:** harness/procedure.
- **where:** z15 branch `origin/z15-resume` (`docs/lab/zq3-run-plan.md`
  addition); `controller.py:276-301` (`ADMITTED`, `FD_ATTR`, `SUPERSEDED`).
- **mechanism, facts:** z15 credits a case only if `probe_sha256`
  (`guest.py`), `candidate_manifest_sha256` and
  `installed_manifest_sha256` are unchanged. Any fix for PM-1, PM-2's
  kernel option or PM-8 changes one of them. r35 then starts at T1 with a
  rebuilt candidate, a re-qualified daemon (Phase 4 step 1a) and, by 125's
  own draft rule, a full review.
- **likelihood and impact:** high that r35 is a full run. More re-pinned
  inputs means more R30-1-style exposure, and T1 is back in the budget.
- **covered?** z15 and 125 exist, but neither says this. Note on both.
- **suggested fix:** decide now which fixes go into one r35 candidate, so
  there is one rebuild. Do not plan r35's budget around resume.

### PM-10: T1's probe is 39 s from its 240 s deadline and has grown every run

- **class:** product performance against a harness bound.
- **where:** `guest.py:102` and `controller.py:339` (`REQUEST_SECONDS_MAX`
  240); sheet 2450.
- **facts:** T1 took 171.7 s (r28), 186 (r29), 192 (r30), 193.5 (r31),
  198.5 (r33) and 200.8 s (r34). The request already uses the maximum.
- **likelihood and impact:** low for r35 (about one in ten, guess). A
  Deadline at T1 stops everything.
- **covered?** No. Watch item, no new task unless T1 passes 210 s.
- **suggested check:** have `p10-admission.py` print per-operation
  durations for T1, so the growth can be attributed.

### PM-11: lower-ranked items

- **Phase 6 memory bar (harness).** r34 passed the first estimate by
  330 MB only after one drain, and the hard gate by 410 MB (2.7 %). A miss
  at Phase 6 comes after Rocky has stopped. f0 to f2 were unreachable and
  zrepl was failing during r34; check f3's memory trend before the window.
- **Run-day drift (procedure).** A dnf kernel, a changed `authorized_keys`
  or an f3 `pkg upgrade` aborts the attempt before any host change (r29
  attempts 1 and 3). Cheap, but it costs the slot.
- **T3 and T4 on this candidate (product).** Their first run in live
  family mode, with the s64 peer-rename check. No specific defect found.
- **T9 itself (product).** hh4 ABANDON and dh4 run for the first time
  (sheet 5275-5279). No specific defect found by reading.

## NEW TASK list

1. **T7 fixture against the test kernel's cgroup files (PM-2).** Confirm
   `CONFIG_SWAP`/`BPF_SYSCALL`/`CGROUP_BPF` in the candidate's `config`; make
   `pod_fixture.py` pass without `memory.swap.max` when the guest has no
   swap (or add `CONFIG_SWAP`); QEMU check of the cgroup files.
2. **T7 SELinux pre-check (PM-3).** Read-only on stock Rocky: the
   `genfscon 9p` label and whether `container_t` may use it; record the
   answer and Paul's decision in the run plan; add `ls -Zd m0` to Phase 9.
3. **Phase 10 dry run past T4 (PM-5).** Phase 0 and fill-time dry run of
   the T6/T8 line, `gbudget` steps, ARM/RESTART argv, `obs` with three
   arguments, `lost-reply`, `k04` and `host_snapshot.py`, on synthetic state.
4. **Guard budget for a full matrix (PM-4).** Measured-time budget table;
   decide on a longer guard or on T9 to T11 before T7.
5. **Daemon phase-probe keepalive (PM-8).** Replace 2 s × 2 with a setting
   that tolerates a pause inside the 10 s bound; tests as above.
6. **T10 precondition after T9's block (PM-7).** Test that `Leases` and
   `Reservations` reach 0 with a blocked m0, and write the run rule for the
   other case.

Additions to existing tasks, not new ones: 225 gets the `stat`/unlink
ambiguity, the `stdout_events` discriminator, the silent-exit list and "fix
in the product, not only in `guest.py`"; z15 and 125 get PM-9.

## What the pre-window rehearsal (025) should exercise

Branch `origin/025-rehearsal` already has a dispatch leg (a refused
`guest.py` request plus a 150 s silent hold through the controller's own
argv) and a phase-probe leg (five rounds from f3). Keep both. Add, all
without stopping Rocky:

- **The T8-form lock probe line on stock Rocky**, after Phase 3 has staged
  the tools. With no hfs mount the probe refuses with exactly the error T8
  expects (`Refused: exact mountpoint, 9p source and mount ID required`,
  ten `checks_not_run`, `rc=10`). This runs the whole 9r4 line: claim
  files, `rocky`, python3.9, `check-lock-report.py`, verdict and check
  file. Use its own file prefix, never `t6-lock` or `t8-lock-refusal`,
  because those names can be claimed only once.
- **`pod_fixture.py` up to its first refusal**, and better a new
  `preflight` mode: `check_runtime`, `check_rootfs` and one `podman run
  --rootfs` of a no-op without the m0 bind, in the run-owned storage roots.
  That covers podman, crun, conmon, seccomp, the MCS level, the cgroup
  path and `inspect` on Rocky's real userland. It cannot see PM-2 (stock
  kernel has swap); the QEMU check covers that.
- **The Phase 10 dry run of PM-5** in Phase 0 (local, no host).
- **A longer and noisier hold.** The 150 s hold is shorter than a T1
  probe (200 s) and a T7 run (315 s). Hold for 320 s, once through the
  controller argv and once through `session.sh`'s `rocky` (15 s × 8), since
  T6 and T7 use the latter.
- **`host_snapshot.py --label rehearsal`** on f3 against a scratch
  directory, to prove f3's python3.12 path and output shape.
- **The read-only SELinux queries of PM-3**, once, not per run.

What no rehearsal on stock Rocky can show: PM-1, PM-6, PM-7, the guest
pause behind R33-1 and PM-8, and anything else that needs the test kernel
with the real daemon.
