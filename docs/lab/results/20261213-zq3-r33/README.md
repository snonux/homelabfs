# zq3-r33: T1 passed; T2 `sync` ended `dispatching-uncertain` when the controller's SSH session to the guest timed out (R33-1), so T3 to T11 did not run; first live-mode run; Rocky restored (2026-12-13)

Run sheet: [filled plan](../20261213-zq3-r33-filled-plan/run-sheet.md)
(fill `264fcf89`, fresh review round 1 GO-READY `80ae37f1`, merged on
`main` `6ea2c27f`; pin commit and tools snapshot `968128c`).
Candidate: the r32 rebuild `349e7ec8…` from `main` `e3440e6`, used as
built (daemon `b7b884b6…` with by4, cy4, qx4 and tx4; guest kernel
`6.1.190-hfs-xz3` and exporter reused from r31;
[candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)).
Live family mode (`LiveFamilies` 92), the first run in it.
Earlier run: [zq3-r31](../20261212-zq3-r31/README.md) (zq3-r32 was
filled but did not run).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T1 `credentials` passed, the correlator
accepted it and it was released. T2 `sync` ended `dispatching-uncertain`
(R33-1). As the sheet requires, the matrix stopped there: T3, T4, T6, T7,
T9, T10, T11 and T8 did not run. T5 `mapped-pressure` stays deferred.

## Outcome

- **T2 `sync` ended `dispatching-uncertain` after 105 s.** The
  controller refused it with "missing complete guest terminal; remote
  state uncertain". The case's `stderr.log` ends with OpenSSH's
  `Timeout, server 10.20.0.123 not responding.` The controller's guest
  SSH runs with `ServerAliveInterval=3` and `ServerAliveCountMax=1`, so
  the session drops when the guest leaves a keepalive unanswered for
  about 3 to 6 s. Unlike R31-1, **no guest session blocked during T2,
  no fence was recorded, no guest phase probe failed or retried, and no
  claim was open on the host at the failure OBSERVE.** See
  [R33-1](#r33-1-t2-sync-lost-its-guest-ssh-session-dispatching-uncertain).
- **T1 passed:** probe 198.5 s, `syscall_success` true, correlated,
  released in 123 s. Recall history after T1: 5 DOMAIN-scope RELEASE
  recalls, 59 advances, 8 self-admissions, no CALL_CONFLICT and no
  EXPECTED_TARGET recall.
- **Live family mode ran for the first time.** The daemon's proposal and
  the signed enrollment both carry `LiveFamilies` 92. Bootstrap reached
  READY 32 s after launch, and both signatures went through
  `sign_watch.py`.
- **by4 and cy4 in the lab:** no `GUEST_PROBE` class appears anywhere in
  the saved evidence, and every OBSERVE shows `probe_retries` 0 with
  `last_probe_retry` "". Neither path was exercised, because no probe
  failed.
- **The guest tick rate stayed correct:** 1.0001 before T1, 0.9999 in
  Phase 11, and 1.0000 over the 779.952 s between them, all
  `verdict=ok`.
- **Rocky was down for 19 min 05 s**, from `stop-rocky` at 19:46:31Z to
  pinned SSH at 20:05:36Z (bhyve restarted at 20:05:19Z). It runs its
  stock kernel `5.14.0-741.34.1.el9_9` again (bhyve PID 18064, boot
  `209010c8-8af8-4a02-a03e-1247091e4bda`), Enforcing, with
  `authorized_keys` back at its pre-run value `48ca9084…`. No relabel
  reboot occurred. U2 removed the test kernel.
- **The operator key copy was removed** at 20:06:12Z (Phase 12 block 3,
  `rm` rc 0, directory empty).

## Authority and Paul's GO

Paul typed "continue on next tasks. zq3 GO." in plain text on 2026-12-13
at 18:07Z. The orchestrator relayed it with these conditions, all of
which held:

- **(a) The helper-refusal rule: confirmed.** It was not needed: no
  pinned helper refused.
- **(b) The memory rule: confirmed.** A short Phase 5 re-estimate stops
  nothing, after either Phase 0b path; Phase 6 is the hard gate. It was
  not needed: Phase 0b took the skip path, and both Phase 5 estimates
  reached the bar ([Memory](#memory)).
- **(c) Live family mode, `LiveFamilies` 92: used**, checked by both
  Phase 8 `jq` lines.
- **(d) Candidate `349e7ec8…` as built: used.**
- **(e) A fresh review of the fill: done**: round 1 was GO-READY
  (`80ae37f1`).

Paul's earlier approval to reboot Rocky was used before the run: Rocky
rebooted onto stock 741.34.1 at 18:59:15Z (PID 4180, boot `537a185a…`),
and this fill pins that state. The run used no other reboot, no kernel
default change, no creation script and no disk overwrite. The hfs-test
guests, the iormesh VMs and the received sink were not touched, and
nothing was forced.

**Precheck.** Before the first step `origin/main` was `6ea2c27f`. The
tools diff from the pin commit `968128c` to `main` touched only
`tools/lab/native-txn-plan.md` and its `.py`, outside the sheet's Phase 0
tool paths. The private sheet is byte-identical to the published one.

**Operator key.** The orchestrator placed the copy under Paul's standing
approval. The operator ran only the sheet's `stat` (600, one link) and
the two Phase 8 signatures through `sign_watch.py`, then Phase 12
block 3. Its content was never read, copied or archived.

**iormesh.** The orchestrator reported that no iormesh session was
reachable, and the run log records that. `rocky-iormesh-check.sh` ran in
Phase 0 (19:37Z) and in Phase 5 block 5 (19:45Z). Both returned rc 0 and
`iormesh-check: clean` (12 eBPF programs, all systemd's). iom1-3 stayed
Stopped throughout. Telling the iormesh side that f3 is free is left to
the orchestrator.

**Laptop.** The `systemd-inhibit` lock `homelabfs-zq3-r33` was listed
before Phase 4, right before `select` and right before `stop-rocky`.

## Timeline

| UTC | Step | Result |
|---|---|---|
| 19:36 to 19:37 | Phase 0 (blocks 1 and 2) | all lines passed; argv `598f9983…`/record `809859f0…`; helper pins 24 helpers, 4 pins, 0 findings; requests pass; LiveFamilies check true; iormesh clean |
| 19:37 | Phase 0b | skip path (swap 0 used); pre, skip and post passes |
| 19:38 to 19:39 | Phase 1 (new, `p1begin` first) | all facts unchanged; memgate `mem-ok` at reading 1; N1 gate GO; dnf #79 unchanged; pod runtime unchanged |
| 19:39 | Phase 1a | `fusefs.ko` (27) and `fdescfs.ko` (26) unloaded; `p1a-unloaded` |
| 19:39 to 19:40 | Phases 2 and 3 | 17 and 18 hashes passed; test kernel entry installed with stock as default; pod manifest `add5bdcc…` as expected; pod build 82 entries |
| 19:41 to 19:44 | Phase 4 | window plan `698e0ceb…`; memgate `mem-ok`; unsupported-before PASS; daemon `b7b884b6…` qualified (first time); window set up (fdescfs `5900ff05:00000059`); `fdescfs.ko` 27 and `fusefs.ko` 28 loaded; observer enrolled (`5e0d14a4…`) |
| 19:44 to 19:46 | Phase 5 | gate GO; estimate +292,003,360 B; one drain; re-estimate +475,085,384 B; Checklist A passed; `select`; Checklist B passed |
| **19:46:31** | **`stop-rocky`** | ACPI shutdown; Stopped by 19:46:35 |
| 19:46:48 to 19:47:23 | Phases 6 and 7 | hard gate +416,733,632 B; host set up (tap100); volume `cb8d6709…` initialised |
| 19:47:51 | Phase 8 launch | READY 19:48:23 (32 s); `usable` ok; LiveFamilies 92 in proposal and enrollment |
| 19:49:20 to 19:50:49 | Phase 8 block 4, Phase 9 | batch plan `19607faf…`; L=2; OBSERVE 3 passed; 2 mounts with `hfs_fdattr`; Enforcing; tick 1.0001 |
| 19:51:18 to 19:57:33 | **T1 `credentials`: PASS** | probe 198.5 s; correlated (`e26761b7…`); release 123 s |
| 19:57:49 to 19:59:41 | **T2 `sync`: dispatching-uncertain** | `next` 105 s; guest SSH keepalive timeout (R33-1) |
| 20:00:03 to 20:00:30 | Case-failure blocks 2 and 2b | failure OBSERVE 7; no fence; owner snapshots complete |
| 20:01:23 to 20:04:57 | Phase 11 | guard SIGTERM; receipt ok; evidence complete; umounts rc 0; observer removed; poweroff; child gone; host cleanup; native unmount; observer key on f3 removed; window restored |
| 20:05:16 to 20:06:14 | Phase 12 | `start-rocky` 20:05:18; SSH 20:05:36; stock check ok; U2; iom1-3 Stopped; operator key copy removed |

## Results by phase

- **Phase 0:** every line passed, including `check-retained9p` (4 cases,
  mapped-pressure deferred, `fd_attr` true), `csh-lint` rc 0, 11 sha256
  pins and the LiveFamilies request check.
- **Phase 0b:** skip path, with swap at 0 used and every VM except Rocky
  Stopped.
- **Phase 1:** boottime `1796721150`, Rocky PID 4180 started at
  18:59:19Z, boot `537a185a…`, 741.34.1 as default and `saved_entry`,
  `next_entry` empty, Enforcing, keys `48ca9084…`, dnf #79 unchanged.
  Memory gate: sum margin 2,582,221 pages, free margin 1,924,883 pages.
- **Phase 1a:** both modules unloaded with Refs 1 and no mounts.
- **Phase 3:** test kernel entry `…-6.1.190-hfs-xz3` installed with
  `next_entry` empty. The stock check passed.
- **Phase 4:** unsupported-before guard `"error": null`, `"exit": 0`,
  `native-unsupported-test: PASS`. Process observer for the new daemon
  bytes: uid 0, gid 0, all fields true. Window setup and qualify passed,
  and the descriptor reports fdescfs supported. Memory gate: sum margin
  2,539,329 pages, free margin 1,911,989 pages.
- **Phase 5:** see [Memory](#memory). Checklist A and Checklist B passed
  in full. `select` set `next_entry` to the test entry, with default and
  `saved_entry` still stock.
- **Phase 6:** idle, bar and descriptor passes.
- **Phase 7:** `vmm_absent_before` and `nmdm_absent_before` true, and the
  volume initialised.
- **Phase 8:** steps in order (host-preflight, launch, proposal,
  guest-ready, admission, enrollment with signature, provision, bind with
  signature, mount-0, mount-1, READY, usable). The summary's outcome was
  `ready` with `observe_sequence_last` 2. No helper refused.
- **Phase 9:** budget GO (83 s after READY). OBSERVE 3 showed both domains
  REOPENED at fence 1, claims at Allocated 6 / Retired 4 / Open 0 each,
  and `transport_high` 1403. Probe retries were 0. Both mounts were
  `version=9P2000.L.hfs1.4` with `hfs_fdattr`. The guest ran Enforcing on
  `6.1.190-hfs-xz3` with the LSM line present and no hfs block line.
- **Phase 10:** T1 passed. T2 was dispatching-uncertain (see
  [Cases](#cases)).
- **Phase 11:** see [Cleanup](#phase-11-cleanup).
- **Phase 12:** all checks passed ([Final state](#final-state)).

## Cases

| Case | Status | Notes |
|---|---|---|
| T1 `credentials` | **PASS**, correlated, released | probe 198.5 s, rc 0; retained OBSERVE 5 SERVING; release 123 s (admission 15.7 s, terminal at 121.9 s) |
| T2 `sync` | **FAIL: dispatching-uncertain** | R33-1; not correlated, not released; payload and evidence kept, never replayed |
| T3 `metadata` | unrun | matrix stopped at T2 |
| T4 `namespace` | unrun | |
| T5 `mapped-pressure` | **deferred** | not re-planned for the 4 MiB canary (plan's `deferred`) |
| T6, T7, T9, T10, T11 | unrun | |
| T8 (K04 guest side) | unrun | no case starts after a failed step |

**T1 recall history** (`recalls.py`, after T1): 5 recalls in total. Two
came at bootstrap (19:48Z, one per domain) and three in T1, all
`RELEASE/VIEW_RELEASE` with scope DOMAIN and outcome COMPLETED, and
`max_blocked_us` 0. The longest phase was RECALL at 1.863 s, and the
longest recall lasted 6.749 s. There were 59 advances and 8
self-admissions. The model expects 35-37 advances and 7-10
self-admissions, so the advance count is above the model (r27 measured
34; observation only). The guest logged three
`attribute re-check failed (recall completed at the same target);
re-stamped` lines and three `observation re-check failed (view moved past
the granted lease)` lines on m0's session. Both kinds are expected.

**Phase 11 recall history** (whole run): 10 recalls, all COMPLETED, with
126 advances and 25 self-admissions. Nine were DOMAIN scope. One was
**ALL scope, at 19:59:10.55Z during T2** (domain `0565586e…`, 10 ACKs,
6.07 s, `max_blocked_us` 0). T2's other recall was a DOMAIN recall at
19:58:37Z (6.28 s).

## R33-1: T2 `sync` lost its guest SSH session (dispatching-uncertain)

**Facts:**
- The controller's `next` ran from 19:57:56Z to 19:59:41Z (105 s). It
  recorded `sync` as `dispatching-uncertain` with error "Refused:
  missing complete guest terminal; remote state uncertain".
  `ctrl-run/sync/stderr.log` (267 bytes) holds only the OpenSSH
  post-quantum warning and `Timeout, server 10.20.0.123 not responding.`
- The controller's SSH argv (`controller.py` `ssh_base`) sets
  `ServerAliveInterval=3` and `ServerAliveCountMax=1`. The bootstrap
  driver uses 15 and 8.
- The guest was admitted in 12,660 ms, with no failure recorded in
  admission (`p10-admission.py`: `failure` null, `deadline_hit` false,
  `etimedout` false). The largest gap was open-root[0] to stat-root[0]
  at 4.1 s.
- The guest kernel logged **nothing** between guest uptime 560 s and
  816 s, which covers all of T2. The only block lines (both sessions,
  `VIEW_WAIT (-112), exporter ERROR 5`) are at 816.4 s, which is
  20:01:34Z, one second after the operator's SIGTERM to the guard. They
  are the runtime's stop, not T2.
- There was no fence: `p11-fence.json` and `t-fail-fence.json` both say
  `"fenced": false`, and `runtime.stderr` is empty. There were no
  `GUEST_PROBE` classes, and `probe_retries` was 0 in every OBSERVE.
- At the failure OBSERVE (sequence 7, 20:00:16Z) both providers' ledgers
  showed `Claims.Open` 0, and no recall was open.
- The run's only ALL-scope recall ran from 19:59:10.55Z to about
  19:59:16.6Z and COMPLETED. The SSH session ended about 25 s later.
- Read in the guest after the failure (20:00:48Z): load average 3.37,
  3.55 and 2.13; no case process left; two `9p-hfs-poll` kworkers in D
  at `hfs_control_request` (alive since boot); `events_unbound`
  kworkers at 16-20 % CPU; 5.5 GB of the guest's memory available and
  swap at 0.
- Whether T2's `msync` returned, and with what, is not known to this
  record. The case's `stdout.log` (9775 bytes) holds the guest's partial
  events. It also holds release tokens, so the operator did not read it.

**Guesses (not verified):**
- The guest left one SSH keepalive unanswered for about 3 to 6 s near
  19:59:35Z. That would be enough to drop a session with the controller's
  3 s / 1 keepalive. Possible causes are CPU pressure from the guest's
  kworkers or a stall in the guest's network path. The record has no
  evidence for either.
- If the keepalive is the cause, the case itself may have completed in
  the guest, and the controller's very tight keepalive turned a short
  guest pause into an uncertain dispatch.

**Next step (not started):** someone allowed to read release-token
files inspects `ctrl-run/sync/stdout.log` for the guest's last event and
any `msync` result. Then a reviewed task decides whether the
controller's guest keepalive (3 s × 1) should match the bootstrap
driver's tolerance, and records what made the guest pause.

## Memory

| Check | Result |
|---|---|
| Phase 1 memgate (19:38:32Z) | `mem-ok` at reading 1; sum margin 2,582,221 pages, free margin 1,924,883 pages |
| Phase 4 memgate (19:42:27Z) | `mem-ok` at reading 1; sum margin 2,539,329 pages, free margin 1,911,989 pages |
| Phase 5 estimate (19:44:36Z) | active-based 15,055,953,440 B against the bar 14,763,950,080 B: **+292,003,360 B**; `drain_recommended` true |
| Phase 5 drain (once) | `debug.uma_reclaim=2`: free pages 2,169,967 to 2,215,270 (+45,303 pages, 185.6 MB); UMA free 299,206,658 to 120,710,570 B |
| Phase 5 re-estimate (19:44:56Z) | **+475,085,384 B**; `short_of_bar` false (rule (b) not needed) |
| Phase 6 hard gate (19:46:58Z) | reclaimable 15,180,683,712 B: **+416,733,632 B**, pass |
| Guard peaks | runtime RSS 45,580,288 B; exporter RSS 281,374,720 B; disk 28,761,088 B |

## Guest tick rate and clocks

- **Before T1 (19:50:18Z):** source `times`, HZ 250, ratio 1.0001,
  `verdict=ok`. The kernel line shows `TICK_ONESHOT=y HZ_PERIODIC=n
  NO_HZ_IDLE=y HIGH_RES_TIMERS=y HZ=250`, and the tick devices on every
  CPU run in mode 1 with `hrtimer_interrupt`.
- **After the stop (Phase 11 step 1c, 20:02:48Z):** ratio 0.9999,
  `verdict=ok`.
- **Joined:** 779.952 s at ratio 1.0000, `verdict=ok`.
- **Workstation clock:** `tick-wall-before-t1` 1797191416.038 and
  `tick-wall-after-t5-p11` 1797192165.384, a difference of 749.35 s. The
  guest's `t0_ns` difference is 890.718 s - 140.798 s = 749.92 s. The
  two agree within 0.6 s.

## Phase 11 cleanup

- The runtime was still serving (READY reached, no FENCED T10). The
  operator sent one SIGTERM to guard PID 11724 at 20:01:33Z, and the
  guard was gone at the first poll. `receipt.json` showed
  `runtime_running_at_guard_exit` false, `runtime_exit` 0, interrupted
  SIGTERM, no record errors, and the exporter as PID 11735. The guard's
  `breach.json` holds only `guard-interrupted SIGTERM`.
- Evidence: `f3-evidence.tar` was complete (53 members) and
  `f3-window-evidence.tar` was complete (18 members). No retry was
  needed. Fence: false.
- 984 timing: 5 OBSERVEs, net max 0.614 s, all below the 2.4 s bound.
  The etimedout scan found nothing.
- Guest unmounts: m0 rc 0 in 0 s and m1 rc 0 in 1 s, leaving a mount
  count of 0. Unmounting added no block line (no R10-2 or 1a4 finding).
- Observer removed (`restored_pre_run` true). grub `next_entry` was
  empty, so the one-shot was consumed and U1 was not needed. No AVC or
  SELinux denial. Full dmesg saved (464 lines). Rocky's
  `systemd-tmpfiles-clean` ran at guest 902.7 s (about 20:03:00Z),
  after T2 and the runtime's stop.
- Poweroff at 20:04:15Z, and the child was gone at the first try
  (20:04:22Z). Host cleanup with `--child-pid 11735` destroyed tap and
  vmm, preserved the vars copy and left the original unchanged.
- Native FUSE mount: listed, unmounted rc 0, recheck `no-native-mount`,
  `p11-unmounted` granted.
- The observer key on f3 was removed with the literal zq3-r33 line. Only
  `rocky-known_hosts` is left.
- Window restore: no output. The summary shows `mount_restored` true and
  `module_retained_by_reviewed_plan` true (`fusefs.ko` stays loaded, as
  the plan allows).

## Final state

- **Rocky:** Running, bhyve PID 18064 (started 20:05:19Z). Kernel
  `5.14.0-741.34.1.el9_9` = grub default = `saved_entry`, `next_entry`
  empty. Boot `209010c8-8af8-4a02-a03e-1247091e4bda`, Enforcing,
  `authorized_keys` `48ca9084…`, no `/.autorelabel`, and vm-bhyve shows
  run 1 only (no relabel reboot). The test kernel and its modules
  directory were removed (U2).
- **f3:** every VM except Rocky Stopped (iom1-3, hfs-test0-2, freebsd).
  `/dev/vmm` lists only rocky, and tap100 is gone. There is no fdescfs or
  fusefs mount. `fdescfs.ko` (27) and `fusefs.ko` (28) stay loaded, as
  the sheet expects. zroot is ONLINE at 27 % capacity.
- **Left on f3 as evidence:** `/var/tmp/hfs-validation-xz3/zq3-r33`,
  `/var/tmp/hfs-20261213-zq3r33-fdq` and
  `/var/tmp/hfs-fdescfs-windows/zq3-r33`.
- **Left on Rocky:** `/root/hfs-zq3-zq3-r33-*`,
  `/var/tmp/hfs-zq3-zq3-r33` and the kernel state journal.
- **Workstation:** the operator key copy was removed. The private
  evidence stays in place.

## Deviations (operator)

- **Two lines in one tool call, twice, both read-only or silent.** In
  Phase 0b the `hpin` line and the `p1begin` line ran in one tool call,
  as two separate wrapper runs (hpin printed nothing, exit 0). In
  Phase 11 step 0 the two `jf` reads of the receipt did the same. Neither
  had a host effect, and each result was read before going on.
- **Heredoc terminator.** In Phase 0 the sha256 block's inner heredoc
  terminator was renamed (EOF2) in the operator's line file only, so it
  would not clash with the wrapper's heredoc. The command is unchanged.
- **Long lines in the background.** The harness moved T1's 198 s probe
  line to the background at 180 s. From then on the operator started each
  long line (T2's `next` and the Phase 11 step 6 loop) as a background
  job writing to its own file, then waited in a bounded foreground loop
  for the wrapper's end line. No task notification was relied on.
- **Extra read-only guest reads after T2** (`t2-fail-guest-dmesg.txt` and
  `t2-fail-guest-ps.txt`, new names). These are evidence only and
  changed nothing.

## What the run proves and what it does not

- It proves that live family mode (`LiveFamilies` 92) bootstraps, signs,
  serves and passes T1 on this candidate, and that by4 and cy4 add no
  noise when no probe fails.
- It proves the restore path again: guard SIGTERM, Phase 11 and
  Phase 12 brought Rocky back to stock in 19 min 05 s of downtime.
- It does not show whether `sync` passes on this candidate. T2 ended
  uncertain for a reason outside the 9p protocol path as far as the
  evidence shows (R33-1). T3 to T11 and T8 remain unrun on any candidate
  after r30.

## Next steps (not started; each needs its own review)

1. R33-1: read T2's `stdout.log` (allowed reader only) and decide
   whether the controller's guest keepalive (3 s × 1) is too tight.
2. Find out what paused the guest, if it did (guest-side CPU or network
   evidence would need a probe that records it).
3. A new fill for the next attempt after that decision. T5 still needs
   its re-plan.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261213-r33/zq3-r33-fill/`:

- `evidence/`: the operator's `RUN-LOG.md`, the wrapper transcript
  (`run-transcript.log`), every pass and reading, the OBSERVEs
  (`observe-p9.json`, `obs-credentials-*.json`, `obs-sync-baseline.json`,
  `obs-sync-fail.json`), T1's correlation record, the recall histories
  (`recalls-t1.txt`, `recalls-p11.txt`), the tick-rate and clock files,
  the guest dmesg, the archives `f3-evidence.tar` and
  `f3-window-evidence.tar`, and the owner snapshots `sync-owner-live.tar`
  and `sync-owner-after.tar`;
- `ctrl-run/`: the controller's case directories (release tokens, never
  read or published);
- `bootstrap-run/`: the bootstrap journal and work files.
