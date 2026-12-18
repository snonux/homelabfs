Review round 1 for task a55p2 (a55 phase 2: NFS7 window tools)

Branch `claude/worker-card-task-jv9m4j`, commit 5258398, reviewed against
its merge base with `origin/main` (a8ff699). Reviewer host: `uname -n` = `vm`
(cloud container). Nothing ran against f3, Rocky, f2 or a guest. There is no
`ask` CLI and no crap-check script in the cloud, so neither was run; that is
not a blocker.

Checks run: <commands and results>
- `bash -n` on nfs7-{net,rocky,serve,client,window}.sh and vms.sh: OK.
- `shellcheck nfs7-*.sh vms.sh` (shellcheck-py): OK, no findings.
- `python3 -m pytest -q test_nfs7_tools.py test_nfs7_client.py
  test_nfs7_window.py test_vms_sh.py test_nfs_scripts.py`: 129 passed, 1
  skipped, 2 failed. The failures are `HungServer::test_nfs_cost` and
  `test_run_base_under_home_is_refused[nfs-cost.sh]` ("ss missing"). They
  fail the same way at the merge base (with one more timeout there), so the
  cause is the container (no `ss`), not this change.
- nfs7 suites alone: 83 passed, 36 subtests passed.
- `go vet ./...`: rc 0 (Go is unchanged).
- Lost tests: Python `test_` methods and Go Test/Fuzz/Benchmark/Example
  names, merge base against HEAD: none missing. `HostScript` was split into
  `HostRig` plus `HostScript`; every test kept its name.
- vms.sh pin: `sha256sum tools/lab/vms.sh` = c22bafb3…6f68f, the hash pinned in
  prepared-lab-preflight.py. The only `-` lines in the diff against
  origin/main are the usage line and the action allowlist. Everything else is
  added: the header comment, the `--dry-run start-guest0` →
  `check-guest0` mapping, `available_bytes`, `refuse_guest0`, `admit_guest0`
  and two case arms. start-lab, stop-lab, start-rocky and stop-rocky are
  byte for byte unchanged.
- Doc checks: `check_doc_size.py` OK (the plan is exactly 600 lines, 37,761
  bytes: at the limit, not over it), `doc_index.py check` OK,
  `check_readme_size.py` OK.
- Mutants (my own; literal replacements, the relevant test class run with
  `-x`): 21 applied, 19 killed, 2 survived.
  - Killed:
    - start-guest0 forgets hfs-test1; the 6 GiB threshold set to 0; the swap
      check removed;
    - serve stop under the pin without `--then-refuse-all/--restart/--g8`;
      fail/hold without the ready-line declaration; cleanup of a volume that
      did not pass; cleanup while the pin holds;
    - net rollback without `--pin-clear`; nic-apply while Rocky runs; switch
      destroyed while it has members;
    - Rocky rollback while pinned; `kernel*` allowed in the dnf transaction; a
      foreign repository allowed; pin-check with no mountinfo treated as "not
      pinned";
    - watchdog counts raw calls minus only dropped (JUKEBOX counted); the
      watchdog stops the daemon instead of failing it; the phase C admission at
      12 GiB; the phase C admission ignoring a running FreeBSD VM;
    - the client's 400-mutation budget disabled.
  - **Survived:**
    - nfs7-client.sh `holder_ok` without its "namespace differs from this
      shell's" check;
    - nfs7-client.sh `do_mount` without its "already mounted" refusal.
- Dangerous-command grep (`kill -9`, `KILL`, `umount -f/-l`, `poweroff`,
  `bhyvectl`, `destroy`, zfs changes, zrepl.yml, /keys, f0, stunnel, CARP,
  exports, iormesh, sink, `rm -rf`), with each guard traced:
  - none of the new tools sends SIGKILL, forces an unmount, lazily unmounts or
    powers off;
  - `vm switch destroy hfsnfs` is guarded by the pin gate, the journal ("made by
    this run") and "no members";
  - `rm -rf "$VOL"` takes validated run and name values and removes only
    PASSED, unpinned and dead volumes; `rm -rf $g` runs on the guest only;
  - iormesh is only read (`rocky-iormesh-check.sh`);
  - f0, exports, stunnel, CARP, PVs, the received sink, zrepl.yml and /keys do
    not appear;
  - the only `vm poweroff` is vms.sh's existing locked lab-fault path, which
    this change does not touch.

BLOCKING: <file:line, problem, how to see it>
1. tools/lab/nfs7-window.sh:851 (`rollback_all`). A dry run of `rollback`
   stops VMs for real. `journaled guest0-started` leads to
   `vms.sh --approved-action stop-lab` with no `APPLY` check, so
   `nfs7-window.sh rollback --run RUN` without `--apply` runs a real
   `vm stop` on the lab guests once the journal holds `guest0-started`. This
   breaks plan §4: the dry run runs only read-only checks. How to see it:
   with the `Rollback` rig of test_nfs7_window.py, use journal
   `intent W5`, `intent guest0-started`, set `APPLY=0 AF=()`, run
   `rollback_all`; the call log is `['vms.sh --approved-action stop-lab']`.
   Fix: print the command unless `APPLY=1`, and add this case to
   `test_dry_run_step_calls_tools_without_apply` or a rollback dry-run test.
2. tools/lab/nfs7-window.sh:828/834 (`volumes`, `unwind_mounts`) with :561
   (`w4`) and :638 (`life`). A rollback after W6 or W7 never stops the w6
   daemon or its dead-man. `volumes()` lists only volumes journaled
   `intent vol NAME`, and only `w8_sub` writes that; W4's `w6` is never
   journaled. So when W6 or W7 STOPs, and again in W9:
   - the w6 `nfs-serve` and its dead-man keep running on f3;
   - the dead-man fires SIGUSR1 on it 120 s after the last heartbeat, and the
     daemon stays up afterwards;
   - W9's end state ("no run process on f3", plan W9) is not reached;
   - `w6` is never marked passed, so W9 never cleans it.

   The rollback tests hide this: they write `vol w6` into the journal by hand
   (test_nfs7_window.py:368, 378, 388), which the real driver never does. How
   to see it: run the real `w4` with `serve` faked, journal `intent W6`, then
   `rollback_all` with the pin clear; the calls are
   `['client ns-down --apply']` and contain no `serve stop --name w6`. Fix:
   journal `intent vol w6` in `w4` (as `w8_sub` does), mark `w6` passed or
   failed at the end of W7, and make the rollback tests build their journal
   through the real step functions, not by hand.
3. Plan §2, phase C, is not enforced. The rule is "during C the daemon's RSS
   ≤ 512 MiB and swap stays 0". No tool reads the daemon's RSS or f3's swap
   during W6-W8: there is no `rss` or `512` in any nfs7 tool, and
   `serve_look` and `watch_tick` read only `nfs-status`. The task requires
   every rule of §2 implemented and tested. With 12 GiB Rocky on a ~16 GiB
   host, this is the check that keeps f3 out of swap. Fix: on each watchdog
   tick, read the run daemon's RSS (`ps -o rss=`) and `swapinfo -k` on f3
   (`nfs7-serve.sh status` can print both). On a breach, run `fail` and STOP.
   Test both refusals with the fakes.

NON-BLOCKING: <suggestions>
- The plan should change to match three deviations, and only the status line
  names them today. Each deviation is safe:
  - **SIGQUIT only (§5.3 says SIGKILL):** safe. The task forbids `kill -9`.
    Go's default SIGQUIT handler dumps and exits even from a deadlock. A
    daemon that ignores SIGQUIT is in uninterruptible I/O, where SIGKILL would
    not help either. Ending PINNED and handing over to R2 is the fail-closed
    choice. §5.3's "then SIGKILL" should read "no SIGKILL; a survivor stays
    PINNED (§8)".
  - **The `--g8` dead-man:** needed, because the plan contradicts itself. §5a
    says the port is "never neither", yet W6.5 and W7 stop the daemon while
    mounted. A ≤ 30 s window (35 s with the 5 s poll), refuse-all after it,
    is a sound reconciliation. §5a should name the W6.5 G8 window and W7's
    restart (refuse-all if it fails) as the only exceptions. Two weak spots:
    - `released` and `g8-deadline.start` are kept per volume, not per
      lifetime. After W6.5's release, a later G8 stop of `w6` would find
      `released` and never start refuse-all. W7 uses `--restart`, so nothing
      breaks today. Clear both at each `start`.
    - Nothing checks that the dead-man still runs before a `--g8` stop.
  - **Drill caps counted from the planned action:** needed and bounded.
    Before the action, the WD or cap from the start applies; after it, the
    cap applies again. Without this, W6.3's numbers (cap 120 s; WD 120 s
    after a hold at about 3 s) could not both hold. The plan's W6 cap line
    should say so.

    One consequence: when the writer completes an operation after the
    hold's tick, `W_LAST > W_T0` and the cap fires one tick before the WD.
    `WD_ACTED=cap` then makes W6.3 report a STOP. This is safe, since fail is
    sent either way, but it is a false STOP.
- A planned `fail` (W6.2) does not set `W_FAILED_AT`, so the grace check to
  `hung` is not armed. A daemon that hangs after the planned fail is caught
  only by the next WD (≤ 120 s later), and W6.2 then reports an unplanned
  action. Arm the grace on a planned fail.
- The dead-man's fail path (nfs7-serve.sh:326) sends SIGUSR1 but never runs
  the grace-then-`hung` step. The plan says "the same fail path"; add the
  grace.
- These text-parsing points fail OPEN (unsafe):
  - `repl_idle` and `repl_done` (nfs7-window.sh:265, 466-471) work from a
    denylist (`replicating|planning|error`) with `done` anywhere. An
    in-progress zrepl state under another word (snapshotting, pruning, a
    renamed step state), or a dump where one job says done while another is
    busy, reads as idle. Use an allowlist of idle states per job.
  - The reply-based progress signal (`calls - jukebox_replies -
    dropped_replies`) counts calls when they are **received**
    (`nfsfront/server.go:302`), not when replies are written. It also counts
    unanswered (`reply == nil`) calls and the ungated NULL and MOUNT
    procedures. A daemon stuck in dispatch that accepts a reconnect's
    retransmit therefore shows "progress". The wall-clock cap still bounds
    this. The plan itself defines progress this way; a written-replies
    counter (Go, a later task) would close it.
  - The grace check treats any `nfs-status` answer as "the daemon is not hung"
    (nfs7-window.sh:341). A daemon whose admin socket answers while its NFS
    path is deadlocked never gets SIGQUIT or refuse-all, so the watch ends
    PINNED. That is the literal plan text, but it misses §5.3's purpose.
    Better: a rise of non-JUKEBOX replies or a completed operation after the
    fail.
  - `low_chains` (nfs7-rocky.sh:196-209) maps an unknown symbolic priority to
    0, which is never reported. It also does not reset `p` or `h` per line, so
    a `type` line without `priority` reuses the last chain's index.
  - `pin_mounts` skips an unreadable mountinfo and swallows awk errors
    (nfs7-rocky.sh:103-108). That is fine as root, but it fails open.
  - W0's sockstat section is empty when `sockstat` errors.

  The following fail closed: the dnf `--assumeno` parser (wrapped rows,
  unknown sections and other locales all refuse), `out_drops`, the PROGRESS
  count (a missing file means no progress), ready-line declarations, the W5
  PASS/SKIP check and `kernel_default`.
- Journal resume edges:
  - **nfs7-net.sh:210-212:** a cut between `cp -p` and writing
    `rocky.conf.before.sha256` leaves both nic-apply and rollback failing on
    `cat` of the missing hash. That is fail-closed, but it does not converge.
    Fall back to comparing the copy with `--conf-sha` or the current conf.
  - **nfs7-rocky.sh:171-175:** a cut after `dnf -y install` but before the
    `result` line makes a re-run journal `installed-before`, and rollback
    `--packages` then refuses. §9 keeps nfs-utils, so this is minor. The
    intent's `before_id` allows a manual undo.
  - **nfs7-rocky.sh:166-171:** the `--assumeno` resolution and the `-y`
    install are two separate resolutions. Install the exact NEVRAs that were
    checked.
- When W5b fails with Rocky up but unreachable (or stuck), `pin_state` reads
  "held" and the window ends `STOP PINNED`. Plan W5b instead calls for W3's
  rollback after a bounded wait for `Stopped`. This is safe (nothing is
  forced), but no mount can exist before W6, so the PINNED label is wrong.
- The two surviving mutants are untested failure cases. Add tests:
  - for the private-namespace check in `holder_ok`. This is the §5.1 property
    that replaces nfs-guard's GuardWiring for the nfs7 tools, so it deserves a
    test;
  - for `mount` refusing a second mount on the same point.
- `refusal-probe` reports a PASS whenever the mount fails for any reason. The
  window does check that `refused_connections` rose, which covers it. In a
  dry run the tool also prints "PASS refusal-probe", which misleads.
- test_nfs_scripts.py excludes nfs7-*. The nfs7 guard is at least as strong
  as nfs-guard's for the hard-mount case:
  - the run-base rule is enforced with realpath on Rocky;
  - a private namespace with a holder and inhibitor;
  - a watchdog that fails, never stops;
  - no workstation mount.

  The namespace check itself is untested (see the mutant above).
- docs: the plan sits at exactly 600 lines and 37,761 bytes. That is not over
  the limit, but any growth from the plan-text changes above needs a split or
  a margin line. The Index entry changed its size class from M to L; it is
  still correct.

Verdict: BLOCKED
