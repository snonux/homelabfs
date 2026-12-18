# Review of task a55p3 (nfs7-rehearse.sh)

> **What:** the reviewer's rounds for a55 phase 3, the off-lab rehearsal script.
> **When:** read before merging branch claude/worker-card-task-4rea29.
> **Sections:** Round 1 (with the workstation-safety and fidelity notes), Round 2.

## Round 1

Reviewed: `origin/claude/worker-card-task-4rea29` (6fba1b0) against
`origin/main` (merge base d0dfcba6). Host: `vm` (cloud container, root).
4 files: `tools/lab/nfs7-rehearse.sh` (new, 648 lines),
`tools/lab/test_nfs7_rehearse.py` (new, 22 tests), `docs/Test-automation.md`
(+12), `docs/lab/NFS7-window-plan.md` (§4, same line count).

```text
Review round 1 for task a55p3
Checks run:
- No `ask` CLI and no crap-check script in the cloud (not blockers). No Go
  file changed, so there are no Go packages (or importers) to test with -race;
  the frozen 9p packages are untouched.
- Read AGENTS.md, docs/Direction.md "Current direction", NFS7-window-plan §4,
  nfs-guard.sh, nfs5-daemon.sh, and the nfs7-window.sh W6-W8 and watchdog code
  that gets sourced.
- bash -n: OK. shellcheck 0.12.0 -x -P tools/lab: OK. (Without -x it shows only
  SC1091/SC2034 info, about the sourced files.)
- pytest test_nfs7_rehearse.py: 21 passed, 1 skipped (NotRoot; this run was
  root). GuardReExec ran for real here (unshare as root) and passed.
- Other lab suites: test_nfs7_window 39 passed, test_nfs7_tools 61 passed,
  test_nfs7_client 11 passed, test_nfs_guard 27 passed (1 skipped).
  test_nfs_scripts: 2 failed (HungServer nfs-cost and its /home subtest)
  because `ss` is missing in this container. nfs-cost.sh is unchanged, so this
  is environmental. The worker reported the same failure.
- Docs: check_readme_size OK, check_doc_size OK (no listed doc grew; the plan
  stays at 600 lines, its size before), check_links OK on both docs, and
  doc_index check OK (no new .md).
- No test removed (the diff only adds). The reviewed nfs7-* tools,
  nfs-guard.sh, goldens and formats are unchanged. No Takeover.md and no
  takeover code.
- Mutants (each against the full test file):
  killed: M1 ",hard" added to the p3 options; M2 `umount -l`; M2b
    `umount --force`; M3 nfs_guard_enter moved after r_setup; M6 $HARD used in
    place of $SOFT; M9 a failed run's directory deleted.
  survived: M4 the 172.31.254.x address-in-use check removed; M5 the cmdline
    provenance check in s_alive removed; M7 `expect_eio 2-writer 50` (the test
    matches the substring "2-writer 5"); M8 a SIGQUIT at cleanup not reported
    as FAIL.
BLOCKING: none
NON-BLOCKING:
1. Untested safety checks (survived mutants M4, M5, M8). The code is correct.
   r_host_checks refuses any inet 172.31.254.x on the host
   (nfs7-rehearse.sh:505), s_alive checks the PID's cmdline against the run's
   own config path (:281), and r_stop_all reports SIGQUIT/SIGKILL as FAIL
   (:560-562). But no test fails if any of them is removed. Suggested fakes:
   `ip -o addr show` printing "inet 172.31.254.1/30" -> FAIL preflight, no
   netns add; a server.pid pointing at an unrelated live PID -> s_alive false,
   nothing signalled; a stub that ignores SIGTERM -> "FAIL server-stop".
2. The test of the 5 s bound is weak (M7): it should match
   `expect_eio 2-writer 5$` as a whole word, or check the step's argv.
3. Time bounds (the orchestrator asked). Per NFS call on soft,timeo=30,
   retrans=2 over TCP: about 3+6+9 = 18 s, then EIO. A JUKEBOX reply is NOT
   bounded by soft (the v3 client retries every ~5 s until a fatal signal), so
   it is bounded only by the window watchdog: WATCHDOG + POLL, then fail, then
   EIO. Per workload: watch's limit CAP + WD + 4*GRACE + 2*POLL (largest
   W8-f: 3000+120+40+10 = 3170 s), after which the run is pinned, the next
   settle fails its umount and ABORT skips every later step. mount and umount
   have `timeout 60`. There is no global wall-clock deadline: if every
   workload ran right up to its cap, the sum would be several hours.
   Suggestion: an overall deadline, for example HFS_NFS7R_DEADLINE, that sets
   ABORT.
4. During a JUKEBOX hold the guard backstop cannot act. Each JUKEBOX reply
   adds to bytes_recv in mountstats, which nfs-guard.sh counts as progress.
   The header's "backstop behind the window's own watchdog" is true in
   general, but not during the drill, where only watch's own limit (about
   290 s at the defaults) ends a failed drill. Worth one sentence in the
   header or the plan.
5. After a pinned or failed workload, the nfs7-client.py process is left
   running (as in the window). Cleanup unmounts before it stops the daemon,
   so the umount gets EBUSY and the mount is left. That is safe: it is only in
   the private namespace and is detached when the last process there exits,
   which happens once the stopped daemon gives the writer an error.
   Optional: after r_stop_all, try one more normal umount.
6. r_mounted uses `findmnt -M`. That canonicalizes the path with readlink(2)
   on the mount point (strace shows it here). It is very likely not an NFS
   RPC, but /proc/self/mountinfo parsing (as nfs7-client.sh's ns_mounts does)
   cannot touch the mount at all. nfs5-daemon.sh has the same pattern.
7. The address check covers host addresses in 172.31.254.0/24, not routes. A
   VPN or docker route that covers 172.31.254.0/30 is not detected. That is
   harmless for the rehearsal (the /30 is more specific), but it could shadow
   a real destination while the run lasts. Optional: check `ip route get
   172.31.254.1` first.
8. Phase C on a workstation: a nonzero VmSwap for the daemon (Fedora zram)
   makes phase_c STOP the step. This fails closed, but it can fail for a
   reason that has nothing to do with the run. The window's message also says
   "f3 swap". Worth a line in the run notes when it happens.
9. Fidelity notes, all intended and stated in the commit or header:
   - W7 and W8 still run after a W6 failure, and each W8 sub-step after an
     earlier one fails (the window stops at the first failure). Per-volume
     mutation counts and order are unchanged, because each W8 sub-step has its
     own volume.
   - No G8 timer and no dead-man.
   - `--pin held --g8` only writes a marker.
   The plan §4 could say that the rehearsal goes on past a failed step.
10. A guard-watchdog intervention (its SIGTERM/SIGQUIT/SIGKILL of the daemon)
    gets no FAIL line of its own, only watchdog.log. In practice the window
    watchdog then sees ALIVE no, and the step fails.
Verdict: PASS
```

## Workstation safety (focus questions)

- **Guard first.** r_main runs only read-only checks (settings, uname, id,
  `ip -o addr show`, `ss`) before `nfs_guard_enter`. That function `exec`s, so
  the outer EXIT trap never runs. r_setup (run directory, netns, veth, build,
  watchdog, volumes, mounts) runs only inside the private namespace. A test
  pins this order (killed M3), and GuardReExec proves it with a real unshare.
- **Run base.** `nfs_guard_mktemp` takes /var/tmp or /run only, after
  realpath, and never uses /home or TMPDIR. A /home base is refused, both dry
  and real.
- **Watchdogs.** Each workload runs under the window's own `watch`. The guard
  backstop is max(WD,300)+4G+2P+60 s (410 s at the defaults), so the window's
  watchdog always acts first. See items 3 and 4 for the JUKEBOX gap.
- **Never.**
  - No `hard`: r_settings and c_mount refuse `*hard*`, and the static test
    kills M1 and M6.
  - No `umount -f` or `-l`: killed M2 and M2b.
  - Nothing under /home: the static test checks for '/home/'.
- **Network.** It refuses if any 172.31.254.x is on the host. NS and HOSTIF are
  set only after they are created, and cleanup deletes only those two. A stale
  name makes `ip netns add` or `ip link add` fail before the variable is set.
- **PIDs.** Each lifetime's PID comes from its own wrapper in the run's mktemp
  directory, and is checked against `nfs-serve --config $VOL/config.json` in
  /proc/PID/cmdline. Nothing is killed by name. SIGKILL comes only in
  r_stop_all, after SIGTERM (15 s) and SIGQUIT (GRACE), and is reported as
  FAIL. s_hung never sends SIGKILL.
- **Cleanup.**
  - After a pass, only `vols/` and a binary the run built are removed, and
    only if pin_state is clear.
  - A failed run keeps its directory whole.
  - A mount that does not unmount normally is kept.

## Fidelity

- The window is sourced unchanged. It does not run `main` when sourced, and
  nfs7-window.sh has no diff.
- The swapped functions keep the same contract:
  - client/serve take the same action names and exit codes (0, 1, 2, and 3
    for kept/survived).
  - The status lines (`LIFETIME X MODE Y`, ALIVE, RSS, SWAP, READY,
    NFSSTATUS) parse correctly in serve_look.
  - pin_state returns clear/held. plan_get and stage_rocky are no-ops.
- None of the sourced W6-W8 code paths call F3, ROCKY or ssh except through
  the overridden functions.
- Workloads, caps, budgets, mutation counts and order are the window's own
  functions with the same arguments, so they match by construction. The
  JUKEBOX drill is the window's `w6_jukebox_drill`, with its own watch_tick,
  watch_act and wd_fail.

uname -n: vm

## Round 2

Reviewed eb9d327 (on top of 6fba1b0) and only the round-1 notes 1-6.
`git diff 6fba1b0 eb9d327`: nfs7-rehearse.sh, test_nfs7_rehearse.py, and
docs/Test-automation.md (3 lines). Host: `vm`.

```text
Review round 2 for task a55p3
Checks run:
- shellcheck -x: OK. pytest test_nfs7_rehearse.py: 30 passed, 1 skipped (the
  non-root test; this run was root).
- Reviewed tools unchanged: `git diff --stat origin/main...HEAD` over
  nfs7-window.sh, nfs7-client.sh, nfs7-client.py, nfs7-serve.sh, nfs7-net.sh,
  nfs7-rocky.sh and nfs-guard.sh is empty.
- Deadline (default 5400 s = 90 min, HFS_NFS7R_DEADLINE, checked as a positive
  whole number):
  - At the deadline the timer writes $RDIR/deadline and sends SIGUSR1 to the
    PID the guard has recorded, but only if that PID is a live run lifetime of
    this run that declared fail_for_good. It checks the lifetime directory
    and the cmdline, as s_signal does.
  - r_step checks the deadline before and after each step: "FAIL deadline"
    is printed once, ABORT is set, and every later step is "not run".
  - An end-to-end run here (sourced, DEADLINE=1, STAGE=run, then
    r_cleanup) printed "FAIL deadline ... expired", "RESULT FAIL", exit 1,
    summary.json result FAIL with deadline_expired true, and kept the run
    directory.
  - The timer exits with its owner, and cleanup stops it first.
- Mount-point access, grepped in code lines for findmnt, stat, readlink,
  realpath, ls, test, find, du, df and [ -X: none touches mnt-a, mnt-b or
  anything below them.
  - r_mounted now parses $MOUNTINFO (/proc/self/mountinfo) only: mount point
    field 5, fstype nfs or nfs4, and a source starting with 172.31.254.1:.
  - The mount points are made once, by mkdir in r_setup, before any mount.
    The `[ -d ]` and mkdir before each mount are gone.
  - The only path uses left are mount(8) and umount(8) and the workload
    (nfs7-client.py --dir/--other).
  - Every remaining `[ -f|-e|-s|-x|-d ]` is on $VOL, $L, $RDIR/deadline, $BIN
    or vols/*/, never on a mount point. readlink is used only on
    /proc/self/ns/mnt.
  - test_mount_state_only_from_mountinfo pins this.
- Mutants:
  - Round-1 survivors, all killed now:
    - M4: address check removed -> test_address_in_use_refused_before_any_netns.
    - M5: cmdline provenance removed -> test_unrelated_live_pid_is_never_signalled.
    - M7: `2-writer 50` -> test_the_5_s_bound_is_exact.
    - M8: silent SIGQUIT -> test_daemon_that_ignores_sigterm_is_a_failed_stop.
  - New, killed:
    - D1: no SIGUSR1 at the deadline.
    - D2: no deadline check before a step.
    - F1: findmnt added to r_mounted.
    - F2: `[ -d "$m" ]` added in c_umount.
  - New, survived: D3, removing r_stop_all from r_unmount_end. The fake
    umount's "busy once" lets the second try pass anyway, and the test
    harness's EXIT trap kills the daemons.
- Docs: check_links OK. check_doc_size failed only on this review file
  (over 150 lines with no summary block), so this file now has one.
BLOCKING: none
NON-BLOCKING:
1. D3 survives. test_cleanup_tries_one_more_umount_after_the_daemons_stop does
   not prove the order. The fake umount could stay busy until the stub's
   server.pid process is gone; that would kill D3.
2. The deadline is checked only between steps. A step that is running when it
   expires goes on until the window's watch limits end it. SIGUSR1 gives the
   blocked workload EIO, but a later restart inside the same step (W7, W8-a,
   W8-d) starts a new, unfailed lifetime. Worst case: deadline plus one step's
   watch limit. Bounded, and it reports FAIL deadline.
3. umount(8) still resolves its path argument. libmount first looks the
   target up in mountinfo as given, so for an exact mount-point path this is
   very likely no NFS call. Same as round 1 item 6, now the last path user;
   no change asked.
4. 90 min is a guess at the real run's length. If a healthy rehearsal takes
   longer, it fails closed with "FAIL deadline"; raise HFS_NFS7R_DEADLINE and
   record the value used.
Verdict: PASS
```

uname -n: vm
