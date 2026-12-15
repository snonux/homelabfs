# zq3-r35: stopped before `stop-rocky` in Phase 3, because the 025 pod preflight found that T7's `podman run` argv puts every option after `--rootfs PATH` (R35-1); no case ran; Rocky never stopped (2026-12-15)

Run sheet: [filled plan](../20261214-zq3-r35-filled-plan/run-sheet.md)
(pin commit `1a3236fd`, candidate `9d4d5af8…`; full review GO after B1
([review](../20261214-zq3-r35-filled-plan/REVIEW-zq3-r35-fill.md)); the
2026-12-15 refresh for dnf #80 and Rocky's reboot onto 741.35.1 reviewed
GO-READY ([refresh review](../20261214-zq3-r35-filled-plan/REVIEW-zq3-r35-refresh.md)),
merged on `main` `d5c30de4`).
Live family mode (`LiveFamilies` 92). Earlier run:
[zq3-r34](../20261214-zq3-r34/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** The run stopped at 06:10Z in Phase 3. It never
reached `select` or `stop-rocky`, so **no test case ran and Rocky was never
stopped**. The pre-window rehearsal (task 025) did its job. Its pod
preflight ran T7's own `podman run` argv once on stock Rocky, and podman
exited 127 because crun tried to exec `--read-only` as the container
command. Without `p3-rehearsal-pod`, `p5ok select` cannot pass, so the
sheet says no window. T5 `mapped-pressure` stays deferred.

## High-water mark and stop classification

- **zq3 high-water mark (furthest test passed and released): T1-T4**,
  first in [zq3-r28](../20261130-zq3-r28/README.md) and again in zq3-r30.
  **r35 did not move it**, because no case ran.
- **Stop classification: harness defect (T7 pod fixture argv), caught
  before the window.** This is not a product defect, and it is not a
  procedure mistake: the sheet's stop rule worked as designed. See
  [R35-1](#r35-1-t7s-podman-run-argv-puts-options-after-the-rootfs).
- R34-1 (the T2 `sync` release `EAGAIN`) was not exercised. Its 225
  diagnostics are still unproven on the lab.

## Authority and GO conditions

- Paul's standing approval (2026-12-13). No per-run GO was needed, and the
  fill and refresh reviews had passed (conditions (a)-(e) and run-day items
  R1-R8 in the operator brief). The orchestrator's run-day comparison
  passed at 05:43:37Z (rc 0, six verdicts OK).
- Pre-checks, 05:59Z: `origin/main` = HEAD = `d5c30de4`, with no diff
  under the Phase 0 tool paths since `1a3236fd`. The run sheet and README
  were byte-equal to the committed filled plan. `systemd-inhibit` listed
  `homelabfs-zq3-r35`. The operator key copy was present (0600, metadata
  only, never read).
- N1 nightly gate: `nightly-gate: GO 08:07 EET 06:07Z []`. dnf #80
  (2026-12-15 00:55) was the newest transaction and the stamp read
  2026-12-15. The 21:25Z deadline for the gate before `stop-rocky` was
  never reached.
- No iormesh session was reachable. Phase 0's iormesh check was clean,
  and since Rocky never stopped there was nothing to tell it.

## Timeline

| UTC | Event |
|---|---|
| 05:59:50-06:00:46 | Phase 0 blocks 1-2 passed |
| 06:00:57-06:01:19 | Phase 0b: swap used 0, so the cycle was skipped (`p0b-pre`, `p0b-skip`, `p0b-post` passes) |
| 06:01:22-06:07:36 | Phase 1 (new attempt, `p1begin` at 06:01:24) passed, including the rehearsal dispatch leg (06:01:44-06:07:07) and `memgate` (06:07:15) |
| 06:07:39-06:07:50 | Phase 1a: fusefs (id 29) and fdescfs (id 28) unloaded normally, `p1a-unloaded` passed |
| 06:08:05-06:08:26 | Phase 2: f3 staging passed (hash, stat, dirs) |
| 06:08:31-06:09:48 | Phase 3 block 1: Rocky staging, test kernel install (next_entry empty), observer stage, pod manifest and build |
| 06:09:55-06:10:06 | Phase 3 block 2: 025 T8-form lock line passed (`p3-rehearsal-lock`) |
| 06:10:09-06:10:23 | Phase 3 block 3: pod request written and matched; **preflight rc 1** |
| 06:10:38 | `pgrant p3-rehearsal-pod`: refused, STOP |
| 06:10:41 | read-only SELinux evidence line (verdict `unavailable`) |
| 06:11:06-06:11:20 | stop path: U2 (test kernel removed while Rocky ran stock), Rocky and f3 checks |
| 06:11:22 | operator key copy removed |

## Results by phase

- **Phase 0:** argv verify, bootstrap check, synthetic shape check
  (four cases, mapped-pressure deferred), the 14 helper pins, csh lint,
  `fill-helper-pins` (24 helpers, 4 pins, 0 findings), requests,
  `LiveFamilies` and the Phase 10 dry run (43 lines, findings `[]`) all
  passed. The iormesh check was clean (140 processes). There were 12 eBPF
  programs, all systemd's (the facts file had 15; recorded, not a finding).
- **Phase 0b:** swap used 0, so the cycle was skipped as the sheet allows.
- **Phase 1:** f3 boottime `1796721150`. Rocky was bhyve PID 27, started
  `Tue Dec 15 05:30:56 2026`, and all other VMs were stopped. Rocky ran
  boot `fe834313-18da-4ed1-ae3f-f172e18b4fcc` on kernel
  `5.14.0-741.35.1.el9_9`, which was also the grub default; next_entry
  was empty. SELinux was Enforcing, `authorized_keys` read `48ca9084…`,
  python3.9 read `f52d9acc…`, and the pod runtime was unchanged.
  The rehearsal dispatch leg passed: `guest.py` refused at its boot check
  as designed, and the 320 s hold exited 0. `memgate`: `mem-ok` on
  reading 1.
- **Phase 1a, Phase 2:** passed (see the timeline).
- **Phase 3:**
  - Block 1 passed. Kernel entry
    `b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3`, initramfs
    `b5b38b69…`, and `check --expect stock` ok. Observer `2e1449dd…`,
    probe `a9854c20…`. The pod manifest was `add5bdcc…` (the same as
    r31, r33 and r34), and the build had 82 entries.
  - Block 2 passed. The T8-form lock line on stock Rocky gave rc 10 with
    T8's refusal, and `lock-check` returned `pass`.
  - **Block 3 failed** (R35-1).
  - Blocks 4-5 (`rocky` hold, rehearsal snapshot) did not run.
- **Phases 4-12 did not run.**

## Cases

T1, T2, T3, T4, T6, T7, T9, T10, T11 and T8 are all **unrun**: the run
stopped before Phase 5. T5 is deferred. No OBSERVE, no release and no
correlation took place.

## R35-1: T7's `podman run` argv puts options after the rootfs

Facts:

- `pod_fixture.py preflight` (request sha256 `3d7cc07a…`, equal on both
  sides) returned rc 1 with `"preflight_pass": false`,
  `"t7_pod_touched": false`, `"container_removed": true` and
  `"audit_avc": []`.
- It reported three failures: `podman run exited 127`,
  `no-op output differs`, and
  `rootfs changed by the runtime` (extras `/etc/mtab`,
  `/run/.containerenv` and `/run/secrets`, none changed).
- podman's stderr: ``Error: /usr/bin/crun: executable file `--read-only`
  not found in $PATH: No such file or directory: OCI runtime attempted to
  invoke a command that was not found``.
- The runtime matched its pins: podman `8d94a8fb…`
  (podman-6:5.8.5-5.el9_9), crun `659867c7…` (crun-1.29.1-1.el9), conmon
  `1ac2a8db…`, seccomp `7dd44119…`.
- In `pod_fixture.py` (`cde57d9b…`, as pinned), `run_args()` builds
  `podman … run --interactive --name NAME --rootfs POD/rootfs --read-only
  --read-only-tmpfs=true …`, followed by the remaining options, then
  python and its arguments. `preflight_args()` derives from `run_args()`,
  so T7's w0 and w1 containers use the same order.
- `podman run --help` (local podman) shows `podman run [options] IMAGE
  [COMMAND [ARG...]]`, and `--rootfs` is a boolean: "The first argument
  is not an image but the rootfs to the exploded container."

Reading (inference, not separately proven on Rocky):

- `--rootfs` takes no value, so `POD/rootfs` is the first positional
  argument. Everything after it, starting with `--read-only`, became the
  container command. That would explain crun's exec of `--read-only`.
- Because the options after the path were never applied, podman did not
  mount `/run` as a tmpfs or keep the rootfs read-only. That would explain
  the three rootfs extras.
- T7 would have failed the same way inside the window, after a Rocky
  stop. The fix is to move `POD/rootfs` (with `--rootfs` kept as a flag)
  to the end of the options, right before the command.
- T7 has never been reached on the lab (high-water mark T1-T4). The 025
  standalone rehearsal of 2026-12-14 could not run the pod leg without a
  fill's staging. So this is the first time this argv has run at all.

## Memory

- Phase 0b (`p0b-pre`): free 2,137,480 pages, inactive 594,757, ARC
  3,642,627,416 bytes (c_min 527,494,912), swap used 0.
- Phase 1 `memgate` (06:07:15Z): free 2,138,397 pages, inactive 594,936,
  reclaimable ARC 760,471. Free margin over the 262,144-page floor:
  **1,876,253 pages**. Sum margin over the 917,504-page floor:
  **2,576,300 pages**.
- Phase 4, the drain readings and Phase 6 were never reached.

## Rocky downtime

**None.** Rocky was not stopped, rebooted or restarted. Its boot ID
`fe834313…` was the same before and after.

## Final state (06:11Z)

- **Rocky:** running, bhyve PID 27, boot `fe834313-18da-4ed1-ae3f-f172e18b4fcc`,
  stock `5.14.0-741.35.1.el9_9` as running kernel, grub default and
  saved_entry, next_entry empty, Enforcing, `authorized_keys` `48ca9084…`.
  After U2, no `hfs-xz3` file is left in `/boot` and no
  `/lib/modules/6.1.190-hfs-xz3`. 11.1 GiB was available and swap used
  was 0.
- **f3:**
  - rocky `Running (27)`, iom1-3, freebsd and hfs-test0-2 Stopped (never
    touched), `/dev/vmm` holds rocky only, swap used 0;
  - no fdescfs or fusefs mount;
  - **fusefs.ko and fdescfs.ko are not loaded.** Phase 1a unloaded them,
    and their reload belongs to Phase 11's window restore, which the
    Phase 3 stop path does not reach. Nothing on f3 needs them while no
    window is open. The next fill's Phase 1a expects them loaded (ids
    28/29), so its facts must account for this.
- **Operator key copy:** removed at 06:11:22Z. `$D/operator` is empty.
  Its content was never read.
- **Left in place as evidence** (disposable, run-owned):
  - f3: `/var/tmp/hfs-validation-xz3/zq3-r35` and
    `/var/tmp/hfs-20261214-zq3r35-fdq` (staged only: no runtime, no
    observer key);
  - Rocky: `/root/hfs-zq3-zq3-r35-{kernel-stage,kernel-state,incoming,pod,tools}`
    and `/var/tmp/hfs-zq3-zq3-r35` (observer, probe, pod rootfs, the
    preflight request and its output).

## Deviations (operator)

- The first Phase 0 line ran with an appended `; echo rc=$?`. The output
  was otherwise unchanged.
- The rehearsal dispatch line (about 5.5 min) was moved to the background
  by the shell tool after 180 s. Its result was read from the line's own
  output with a bounded foreground loop. No notification was waited for,
  and no second copy ran.
- The sheet names no evidence files for U2 on a Phase 3 failure, so the
  operator used `p3x-` names.
- The brief named the filled plan directory `20261213-…`. The actual
  directory is `20261214-zq3-r35-filled-plan`, which is the one used.
- Sheet text: Phase 10's R10-2 check still names r34's m1 session ID
  (`caafea66…`); r35's m1 is `8ecaccd8…`. It was not reached.

## Gaps

- Phase 3 blocks 4-5, the Phase 4 phase-probe leg and everything after
  them are untested on the lab for this candidate.
- The SELinux evidence query was `unavailable` (`seinfo` not installed),
  so PM-3 evidence still rests on the 2026-12-14 standalone rehearsal
  (`nfs_t`, `virt_use_nfs` on).

## Next steps (not started; each needs its own review)

1. Fix `run_args()` in `tools/lab/retained9p/pod_fixture.py` to put
   `POD/rootfs` last before the command. Add a test that asserts the
   argv order, so that no option follows the rootfs path.
2. Re-fill for a new run. The pin commit changes, `pod_fixture.py` is
   re-pinned, and Phase 1a's facts account for fusefs/fdescfs not being
   loaded on f3 (or the modules are reloaded by a reviewed step first).
3. Start the run at T1.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261214-r35/zq3-r35-fill/`:

- `evidence/`: `RUN-LOG.md`, every pass and reading, `p1-rehearsal.json`,
  `rh-t8-lock.*`, `rh-lock-check.json`, `rh-pod-request.json`,
  `rh-pod-preflight.json`, `rh-selinux.json`, `p3x-*`;
- `vars.env` (`PM` only);
- `p0-iormesh-20261215T060045Z.txt`.
