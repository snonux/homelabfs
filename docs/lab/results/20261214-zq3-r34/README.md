# zq3-r34: T1 passed; T2 `sync` ran and was correlated, but its release failed with a guest `EAGAIN` (R34-1), so T3 to T11 did not run; high-water mark unchanged; Rocky restored (2026-12-14)

Run sheet: [filled plan](../20261213-zq3-r34-filled-plan/run-sheet.md)
(r33 fill moved to the pin commit `207720b0`, y15's R33-1 fix; review
round 1 BLOCKED on B1, round 2 GO-READY
([review](../20261213-zq3-r34-filled-plan/REVIEW-zq3-r34-fill.md)), merged
on `main` `c858aa86`).
Candidate: the r32 rebuild `349e7ec8…`, used as built (daemon
`b7b884b6…`, guest kernel `6.1.190-hfs-xz3`;
[candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)).
Live family mode (`LiveFamilies` 92), the second run in it.
Earlier run: [zq3-r33](../20261213-zq3-r33/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T1 `credentials` passed, was correlated and was
released. T2 `sync` ran (its `msync` case returned success), and the
correlator accepted it. **Its release then failed**: the guest's release
step got `EAGAIN` and the controller recorded
`release-dispatching-uncertain` (R34-1). The sheet forbids a second
release, so the matrix stopped there. T3, T4, T6, T7, T9, T10, T11 and T8
did not run. T5 `mapped-pressure` stays deferred.

## High-water mark and stop classification

- **zq3 high-water mark (furthest test passed and released): T1-T4**,
  first in [zq3-r28](../20261130-zq3-r28/README.md) on 2026-11-30 and
  again in zq3-r30 on 2026-12-11. **r34 did not move it.** r34 passed
  and released T1 only. T2 ran, was correlated, and failed at release.
- **Stop classification: product defect (provisional).** The harness
  worked as designed. The release dispatch reached the guest, the guest
  process ran to its terminal event, and SSH stayed up (y15's
  `transport.json`: `exited`, returncode 1, `ssh_error_exit` false,
  `killed_by_controller` false, silent for only 0.008 s before the end).
  A guest filesystem syscall in the release then returned `EAGAIN` to user
  space. A filesystem syscall that returns `EAGAIN` is a product-path
  failure (guest 9p-hfs bridge or host admission), not a transport or
  procedure failure. The classification stays provisional until someone
  allowed to read release tokens has read the release's `stdout.log` and
  confirmed which syscall failed (see [R34-1](#r34-1-t2-sync-release-failed-with-eagain)).
  Superseded: the token-free transport fields show the payload `stat`
  failed; see [the R34-1 note](../../R34-1-release-eagain.md).
- **r33's R33-1 (lost guest SSH) did not recur.** With y15's keepalive at
  10 s × 6, all four dispatches (T1 probe and release, T2 `next` and
  release) kept their transport.

## Outcome

- **T2 `sync` release failed after 32.9 s** with
  `release-dispatching-uncertain`. Phase 11's etimedout scan reads the
  release log through `p10-admission.py`, which prints a summary only. It
  shows admission in 9,340.6 ms, then
  `failure: BlockingIOError [Errno 11] Resource temporarily unavailable:
  'sync'` at +28.3 s, and the terminal event at +32.2 s. `etimedout` was
  false. No guest kernel line came near the failure.
  The orchestrator read the token-free fields of the private
  `evidence/t2-release-transport.json` on 2026-12-14 (task 225):
  - `stdout_events` 12;
  - `outcome` exited, `returncode` 1;
  - `guest_seconds_first_to_last_event` 32.19;
  - `last_progress.event` `terminal`, `syscall_success` false.
- **T2's case itself passed:** `next` took 124.1 s with `syscall_success`
  true (admission 7.9 s, no deadline, no `ETIMEDOUT`). The transport
  exited 0, and the correlator accepted the case (`3e6a0657…`). So r34 is
  the first run since r30 in which `msync(MS_SYNC)` returned success.
- **T1 passed:** probe 200.8 s, `syscall_success` true, correlated
  (`7031d7f1…`), released in 124.8 s.
- **Bootstrap:** READY came 31 s after launch. Both signatures went
  through `sign_watch.py`, and `LiveFamilies` 92 appeared in both the
  proposal and the signed enrollment.
- **No fence, no probe noise:** `"fenced": false` in both fence records,
  no `GUEST_PROBE` class, `probe_retries` 0 in all 6 OBSERVEs.
- **The guest tick rate stayed correct:** 0.9998 before T1, 0.9999 in
  Phase 11, and 1.0000 over the 864.7 s between them, all `verdict=ok`.
- **Rocky was down for 20 min 40 s**, from `stop-rocky` at 06:36:08Z to
  pinned SSH at 06:56:48Z (the bhyve process was gone from 06:36:12Z to
  06:56:27Z). It runs its stock kernel `5.14.0-741.34.1.el9_9` again
  (bhyve PID 79643, boot `fa5ae449-399b-45a0-b2d6-03bb62142444`),
  Enforcing, with `authorized_keys` back at `48ca9084…`. There was no
  relabel reboot, and U2 removed the test kernel.
- **The operator key copy was removed** at 06:57:23Z (Phase 12 block 3,
  `rm` rc 0, directory empty).

## Authority and GO conditions

Paul's standing approval of 2026-12-13 (AGENTS.md: no GO needed once a
fill has passed review) covered the run. The orchestrator's conditions
were all met:

- **(a) The helper-refusal rule: confirmed.** It was not needed: no
  pinned helper refused.
- **(b) A short Phase 5 re-estimate stops nothing; Phase 6 is the hard
  gate: confirmed.** It was not needed: both Phase 5 estimates reached
  the bar, and Phase 6 passed by +410,289,528 B ([Memory](#memory)).
- **(c) Live family mode, `LiveFamilies` 92: used**, checked by both
  Phase 8 `jq` lines (rc 0, `true`) and by the Phase 0 request check.
- **(d) Candidate `349e7ec8…` as built: used.** Process observer PASS for
  daemon `b7b884b6…`.
- **(e) Fill review done:** round 2 GO-READY.

The run used no extra Rocky reboot, no kernel default change, no creation
script and no disk overwrite. Nothing was forced, and no memory was freed
beyond the sheet's one reviewed drain. The hfs-test guests, the iormesh
VMs, the received sink, zrepl, apcupsd and wg0 were not touched.

**Precheck (06:25Z).** `origin/main` = `c858aa86`. The private sheet was
byte-identical to the published one. The orchestrator's run-day
comparison gave six OK verdicts and 30 unpinned CHECK lines, and
`git diff 207720b0..c858aa86` over the pinned paths was empty.

**Operator key.** The copy was placed under the standing approval. The
operator ran only the sheet's `stat` (600, one link, 119 bytes), the two
Phase 8 signatures through `sign_watch.py`, and Phase 12 block 3. The
key's content was never read, copied or archived.

**iormesh.** No iormesh session was reachable, and the run log records
that. `rocky-iormesh-check.sh` ran in Phase 0 (06:28Z) and in Phase 5
block 5 (06:35Z). Both returned rc 0 and `iormesh-check: clean`
(12 eBPF programs, all systemd's). iom1-3 stayed Stopped throughout.

**Laptop.** The `systemd-inhibit` lock `homelabfs-zq3-r34` was listed
before Phase 4, right before `select` and right before `stop-rocky`.

**Homelab context.** f0, f1 and f2 have been unreachable since
2026-12-13 22:15Z. zrepl f3 to f2 fails, and apcupsd reports
"Communications with UPS lost". Paul said "continue". The run touched
none of these: f3 kept its local zrepl snapshots, and nothing was
replicated during the run.

## Timeline

| UTC | Step | Result |
|---|---|---|
| 06:28 to 06:29 | Phase 0 (blocks 1 and 2) | all lines passed: argv `579531b3…`, bootstrap plan `51ef86f8…`, check-retained9p 4 cases (mapped-pressure deferred); helper pins 24 helpers, 4 pins, 0 findings; requests pass; LiveFamilies true; empty pin diff; iormesh clean |
| 06:29 | Phase 0b | skip path (swap 0 used) |
| 06:29 | Phase 1 (`p1begin` first) | facts unchanged (boottime 1796721150, PID 18064); memgate `mem-ok` at reading 1; N1 gate GO; dnf #79 unchanged; pod runtime unchanged |
| 06:30 | Phase 1a | `fdescfs.ko` (27) and `fusefs.ko` (28) unloaded |
| 06:30 to 06:31 | Phases 2 and 3 | hashes passed; test kernel entry installed with stock as default; pod manifest `add5bdcc…`; pod build 82 entries |
| 06:31 to 06:34 | Phase 4 | window plan `8a8fa894…`; memgate `mem-ok`; unsupported-before PASS; daemon qualified; window set up (fdescfs `5900ff07:00000059`); `fdescfs.ko` 28 and `fusefs.ko` 29 loaded; observer enrolled (`80ee8642…`) |
| 06:34 to 06:36 | Phase 5 | gate GO; estimate +330,718,064 B; one drain; re-estimate +482,804,160 B; Checklist A passed; `select` 06:35:47; Checklist B passed |
| **06:36:08** | **`stop-rocky`** | ACPI shutdown; Stopped by 06:36:12 |
| 06:36 to 06:37 | Phases 6 and 7 | hard gate +410,289,528 B; host set up (tap100); volume `42e7228e…` initialised |
| 06:37:06 | Phase 8 launch | READY 06:37:37 (31 s); `usable` ok; LiveFamilies 92 in proposal and enrollment |
| 06:38 to 06:39 | Phase 8 block 4, Phase 9 | batch plan `17e8c59c…`; L=2; OBSERVE 3 passed; 2 mounts with `hfs_fdattr`; Enforcing; tick 0.9998 |
| 06:40:21 to 06:46:30 | **T1 `credentials`: PASS** | probe 200.8 s; correlated; release 124.8 s |
| 06:47:41 to 06:51:04 | **T2 `sync`: case passed, release FAILED** | `next` 124.1 s, correlated; release 32.9 s, `EAGAIN` (R34-1) |
| 06:51:27 to 06:51:46 | Case-failure blocks 2 and 2b | failure OBSERVE 8; no fence; owner snapshots complete |
| 06:52:19 to 06:55:46 | Phase 11 | guard SIGTERM 06:52:25; receipt ok; evidence complete; umounts rc 0; observer removed; poweroff; child gone; host cleanup; native unmount; observer key on f3 removed; window restored |
| 06:56:26 to 06:57:23 | Phase 12 | `start-rocky`; SSH 06:56:48; stock check ok; U2; iom1-3 Stopped; operator key copy removed |

## Results by phase

- **Phase 0:** every line passed, including `csh-lint` rc 0, `hpin`,
  `okpin`, the 12 sha256 pins and `git diff 207720b0..c858aa86` over the
  pinned paths (empty).
- **Phase 1:** Rocky boot `209010c8…`, 741.34.1 as default and
  `saved_entry`, `next_entry` empty, Enforcing, no `/.autorelabel`, keys
  `48ca9084…`, python3.9 `f52d9acc…`. Memory gate sum margin 2,556,879
  pages.
- **Phase 4:** unsupported-before guard `"error": null`, `"exit": 0`,
  `native-unsupported-test: PASS`. Process observer: uid/gid 0, PASS.
  Qualify: error null, exit 0. Descriptor: fdescfs supported. Memory gate
  sum margin 2,522,893 pages.
- **Phase 5:** see [Memory](#memory). Checklists A and B passed in full.
- **Phase 8:** every step ok, in order. Summary outcome `ready`,
  `observe_sequence_last` 2, no helper refused. The batch fill wrote
  `lock-m0.json`, `lock-m1-t8.json` and `pod-request.json` with no
  refusal.
- **Phase 9:** budget GO (77 s after READY). OBSERVE 3: both domains
  REOPENED at fence 1, claims Allocated 6 / Retired 4 / Open 0 each,
  `transport_high` 1278. Both mounts `version=9P2000.L.hfs1.4` with
  `hfs_fdattr`. The guest ran Enforcing with the LSM line present and no
  hfs block line.
- **Phase 10:** T1 passed. T2's case passed, and its release failed.
- **Phases 11 and 12:** see [Phase 11 cleanup](#phase-11-cleanup) and
  [Final state](#final-state).

## Cases

| Case | Status | Notes |
|---|---|---|
| T1 `credentials` | **PASS**, correlated, released | probe 200.8 s; baseline OBSERVE 4, retained 5 SERVING; release 124.8 s (admission 13.5 s, largest gap 7.6 s at open-root[0] to stat-root[0]) |
| T2 `sync` | **FAIL at release** | `next` 124.1 s, `syscall_success` true; retained OBSERVE 7; correlated `3e6a0657…`; release `release-dispatching-uncertain` (R34-1); never re-released |
| T3 `metadata`, T4 `namespace` | unrun | matrix stopped at T2's release |
| T5 `mapped-pressure` | **deferred** | not re-planned for the 4 MiB canary |
| T6, T7, T9, T10, T11, T8 | unrun | no case starts after a failed step |

**T1 recall history** (`recalls.py`): 5 recalls, two at bootstrap and
three in T1. All were `RELEASE/VIEW_RELEASE`, DOMAIN scope, COMPLETED,
with `max_blocked_us` 0. There were 59 advances and 9 self-admissions, and
no CALL_CONFLICT or EXPECTED_TARGET recall. The guest logged the expected
`observation re-check failed (view moved past the granted lease)` (3) and
`attribute re-check failed (recall completed at the same target);
re-stamped` (2) lines on m0's session.

**Whole-run recall history** (Phase 11): 11 recalls, all COMPLETED,
`max_blocked_us` 0, 130 advances, 25 self-admissions. Ten were DOMAIN
scope. **One was ALL scope, at 06:49:05.89Z during T2's `next`**
(10 ACKs, 6.55 s). The last recall, `909555ea…` (DOMAIN, m0's domain
`555ac350…`), started at 06:50:53.55Z and ended about 5.63 s later,
inside T2's release window.

## R34-1: T2 `sync` release failed with EAGAIN

**Facts:**
- The release ran from 06:50:31Z to 06:51:04Z. Its token-free
  `release/transport.json` shows `outcome` `exited`, `returncode` 1,
  `seconds_dispatch_to_end` 32.874, `seconds_silent_before_end` 0.008,
  `ssh_error_exit` false, `killed_by_controller` false, and
  `last_progress` `terminal` with `syscall_success` false. This is a
  guest-side failure reported over a live transport, not a lost session
  (R33-1) and not a timeout.
- `p10-admission.py` over the release log (summary only) reports
  admission in 9,340.6 ms, then `BlockingIOError`, errno 11, detail
  `Resource temporarily unavailable: 'sync'` at +28,271 ms, then the
  terminal event at +32,191 ms. `deadline_hit` and `etimedout` were
  false.
- Recall `909555ea…` on m0's domain ran from 06:50:53.55Z for about 5.6 s.
  Admission ended about 06:50:41Z and the failure came about 06:51:00Z, so
  the recall spans the time just before the failure. It COMPLETED with
  `max_blocked_us` 0.
- The guest kernel logged no hfs line between guest uptime 535.6 s and
  912.5 s, and in particular no `retry limit reached` line (the R19-1
  signature) and no block line. The block lines at 912.5 s
  (`VIEW_WAIT (-112), exporter ERROR 5`, both sessions) are the
  runtime's stop after the operator's guard SIGTERM.
- At the failure OBSERVE (sequence 8), both providers showed
  `Claims.Open` 0 with no pending claim. No fence was recorded, and
  `runtime.stderr` was empty.
- The controller's state for `sync` is `release-dispatching-uncertain`.
  The sheet's mid-release rule applies: the guest consumes the retention
  record before its first unlink, so the leaf may be partly released. No
  re-release or replay was made. The leftovers stay in the guest volume
  as evidence, and the sheet has no command to inspect the leaf, so
  nobody inspected it.

**Guesses (not verified; superseded by [the R34-1 note](../../R34-1-release-eagain.md),
which places the failure at the payload `stat`):**
- The release's unlink or rmdir of the `sync` payload met a host BLOCKED
  answer while recall `909555ea…` was running. The guest bridge then
  returned `EAGAIN` to user space instead of waiting and retrying, as
  1h4, re4 and qe4 do on the case path. That would make R34-1 a release
  path that lacks the retry the case path has.
- `'sync'` is the name that guest.py's release step reports, so the
  failing call could be on the payload file named `sync` or on the leaf.

**Next step (done by task 225 without reading `stdout.log`; kept as history):** someone allowed to read release-token files
reads `ctrl-run/sync/release/stdout.log` for the failing syscall and the
guest's last events. Then a reviewed task decides whether the guest
bridge (or guest.py's release) must retry `EAGAIN` during a concurrent
recall, as the case path does.

## Memory

| Check | Result |
|---|---|
| Phase 1 memgate (06:29:30Z) | `mem-ok` at reading 1; sum margin 2,556,879 pages |
| Phase 4 memgate | `mem-ok` at reading 1; sum margin 2,522,893 pages |
| Phase 5 estimate (06:35Z) | active-based 15,094,668,144 B against the bar 14,763,950,080 B: **+330,718,064 B**; `drain_recommended` true |
| Phase 5 drain (once) | `debug.uma_reclaim=2`: free pages 2,360,966 to 2,398,626 (+37,660 pages, 154 MB); UMA free 264,570,062 to 115,707,230 B |
| Phase 5 re-estimate | **+482,804,160 B**; `short_of_bar` false (rule (b) not needed) |
| Phase 6 hard gate | reclaimable 15,174,239,608 B: **+410,289,528 B**, pass |
| Guard peaks | runtime RSS 45,137,920 B; exporter RSS 275,415,040 B; disk 28,922,368 B |

## Guest tick rate and clocks

- **Before T1 (06:39:26Z):** source `times`, HZ 250, ratio 0.9998,
  `verdict=ok`, with `TICK_ONESHOT=y HZ_PERIODIC=n NO_HZ_IDLE=y
  HIGH_RES_TIMERS=y HZ=250` and `hrtimer_interrupt` on every CPU.
- **Phase 11 step 1c:** ratio 0.9999, `verdict=ok`.
- **Joined:** 864.703 s at ratio 1.0000, `verdict=ok`.
- **Workstation clock:** `tick-wall-before-t1` 1797230366.850 and
  `tick-wall-after-t5-p11` 1797231201.427, a difference of 834.58 s. The
  guest's `t0_ns` difference is 968.133 s - 133.482 s = 834.65 s. The two
  agree within 0.1 s.

## Phase 11 cleanup

- The runtime was still serving. One SIGTERM went to guard PID 72698 at
  06:52:25Z, and the guard was gone by the second poll (06:52:37Z). The
  receipt shows `runtime_running_at_guard_exit` false, `runtime_exit` 0,
  `guard-interrupted SIGTERM` as the only violation, no record errors,
  and the exporter as PID 72709.
- Evidence: `f3-evidence.tar` complete (53 members) and
  `f3-window-evidence.tar` complete (18 members), no retry. Fence false.
  984 timing: 6 OBSERVEs, net max 2.2 s, below the 2.4 s bound.
- Guest unmounts: m0 rc 0 in 0 s and m1 rc 0 in 1 s, leaving a count of 0.
  No new block line appeared.
- Observer removed (`restored_pre_run` true, `48ca9084…`). `next_entry`
  empty (U1 not needed). No AVC or SELinux denial. Full dmesg saved
  (462 lines). `systemd-tmpfiles-clean` ran at guest 900.3-902.7 s, after
  T2's release failure (about guest 827 s), so it is not involved.
- Poweroff at 06:55:04Z, and the child was gone at try 2 (06:55:16Z).
  Host cleanup with `--child-pid 72709` destroyed tap and vmm; the
  original vars were unchanged.
- Native FUSE mount: listed, unmounted rc 0, recheck `no-native-mount`,
  `p11-unmounted` granted. The observer key on f3 was removed, leaving
  only `rocky-known_hosts`.
- Window restore: no output. The summary shows `mount_restored` true and
  `module_retained_by_reviewed_plan` true (`fusefs.ko` stays loaded).

## Final state

- **Rocky:** Running, bhyve PID 79643 (started 06:56:27Z). Kernel
  `5.14.0-741.34.1.el9_9` = grub default = `saved_entry`, `next_entry`
  empty. Boot `fa5ae449-399b-45a0-b2d6-03bb62142444`, Enforcing,
  `authorized_keys` `48ca9084…`, no `/.autorelabel`, vm-bhyve run 1 only.
  The test kernel and its modules were removed (U2).
- **f3:** every VM except Rocky Stopped. `/dev/vmm` lists only rocky, and
  tap100 is gone. There is no fdescfs or fusefs mount. `fdescfs.ko` (28)
  and `fusefs.ko` (29) stay loaded. zroot is ONLINE at 27 %.
- **Left on f3 as evidence:** `/var/tmp/hfs-validation-xz3/zq3-r34`,
  `/var/tmp/hfs-20261213-zq3r34-fdq` and
  `/var/tmp/hfs-fdescfs-windows/zq3-r34`.
- **Left on Rocky:** `/root/hfs-zq3-zq3-r34-*`, `/var/tmp/hfs-zq3-zq3-r34`
  (including T2's possibly partly released leaf) and the kernel state
  journal.
- **Workstation:** the operator key copy was removed. The private
  evidence stays in place. The `homelabfs-zq3-r34` inhibitor belongs to
  the orchestrator and was left to it.

## Deviations (operator)

- **Long lines in the background.** The harness moved T1's 200 s probe to
  the background at 180 s. After that, the operator started each long
  line (T1 and T2 releases, T2 `next`, `rockywait`) as a background job
  and waited for the wrapper's end line in bounded foreground loops. No
  task notification was relied on.
- **A mistyped poll path after T1's release** (about 3 minutes; read-only,
  no host contact). The release had ended at 06:46:30Z and T2 started at
  06:47:41Z, so about 1 minute of guard time was lost. From T2's release
  on, background output went to files the operator named.
- **One read-only line ran twice.** In Phase 11 step 2,
  `p11-block-before-umount.txt` came out empty the first time, because an
  outer display filter failed and `tee` died on SIGPIPE. The line ran once
  more. The mountinfo listing was also repeated for the same reason.
- **One extra read-only check** before `start-rocky` (`vm list`,
  child-gone, no-vmm). XP was appended to `vars.env` so that the wrapper
  could use it.

## What the run proves and what it does not

- It proves that y15 fixed R33-1's failure mode: four long dispatches
  kept their SSH transport, and T2's `sync` case completed with
  `syscall_success` true and was correlated.
- It proves the restore path again: Rocky back on stock in 20 min 40 s.
- It does not raise the high-water mark. T2's release failed on a
  product-path `EAGAIN`, and T3 to T11 remain unrun on any candidate after
  r30.

## Next steps (not started; each needs its own review)

1. R34-1: read `ctrl-run/sync/release/stdout.log` (allowed reader only)
   for the failing syscall, then decide the fix (an `EAGAIN` retry on the
   release path during a concurrent recall).
2. Decide whether the next fill may resume from T2's release or must
   start at T1 (Direction: resume from the last released test).
3. A new fill for the next attempt. T5 still needs its re-plan.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261213-r34/zq3-r34-fill/`:

- `evidence/`: `RUN-LOG.md`, every pass and reading, the OBSERVEs
  (`observe-p9.json`, `obs-credentials-*.json`, `obs-sync-*.json`), both
  correlation records, `t2-release.json`, `t2-release-transport.json`,
  `t-fail-transport.json`, `p11-etimedout-scan.jsonl`, the recall
  histories, the tick-rate and clock files, the guest dmesg, the archives
  `f3-evidence.tar` and `f3-window-evidence.tar`, and the owner snapshots
  `sync-owner-live.tar` and `sync-owner-after.tar`;
- `r34-operator-wrapper.log`: the wrapper's START/END line for every
  sheet line;
- `ctrl-run/`: the controller's case directories (release tokens, never
  read or published);
- `bootstrap-run/`: the bootstrap journal and work files.
