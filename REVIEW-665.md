# Review round 1 for task 665

Branch `claude/task-665-homelabfs-uqygjd` (commit e34e129), reviewed against
`origin/main` (merge base 50b8221). Host: `vm` (`uname -n`). Reviewed as safety
code: these scripts run with sudo on Paul's laptop.

```text
Review round 1 for task 665
Checks run:
- git diff origin/main...origin/claude/task-665-homelabfs-uqygjd: 9 files,
  tools/lab and docs/Test-automation.md only. No Go, no golden or format
  change, no Takeover change. In scope.
- bash -n tools/lab/nfs*.sh: OK. shellcheck: not installed here.
- (cd tools/lab && python3 -m unittest test_nfs_scripts test_nfs_guard), as
  root: Ran 42 tests, OK (77 s).
- No Go package changed, so there is no -race run and no frozen 9p package
  run. The `ask` CLI and crap-check.sh do not exist in the cloud: not run,
  not a blocker.
- Mutants (test_nfs_guard + test_nfs_scripts.GuardWiring): killed 5 of 6:
  cmdline check removed (1 failure), run base widened to /* (2),
  SIGQUIT removed (1), nfs_guard_enter made a no-op (1), nfs_guard_enter
  removed from nfs2-namespace.sh (1). SURVIVED: _nfs_guard_rx summing
  $6 in place of $5 (no test reads mountstats). By inspection a further
  survivor: dropping setpriv from the sudo path (every namespace test runs
  as root and takes the root branch).
- Privilege drop, run by hand as a non-root user with NOPASSWD sudo:
  Uid/Gid real=eff=saved=fs = the caller's, CapPrm/CapEff/CapAmb 0, new
  mount namespace, args 'a b' and '$(id)' passed literally, env kept.
- Run base, tried by hand: /var/tmp/../home, a /var/tmp symlink to /home,
  /run/../tmp, /var/tmpx, /dev/shm, relative var/tmp, a newline in the
  path: all refused or resolved inside /var/tmp. Not bypassed.
- tools/docs/check_doc_size.py, check_readme_size.py: OK.
- Red first: annotated in the commit (GuardWiring, HungServer.test_nfs1,
  test_run_base_under_home_is_refused).
- Lost tests: none (the one removed line in test_nfs_scripts.py is the
  TMPDIR env of an existing class).

BLOCKING:
1. tools/lab/nfs-guard.sh:58-63: the caller's whole environment is put on
   sudo's command line (env -i "${envv[@]}"). sudo 1.9 stays alive as the
   parent for the whole run, so every variable (tokens, API keys, session
   secrets) is readable by any local user in ps / /proc/PID/cmdline for the
   length of the run, and sudo logs the full command line to syslog/the
   journal, which keeps it. Seen: running a probe as a non-root user with
   SECRET=TOPSECRET, `ps -eo user,args` shows a root-owned
   `sudo -n -- unshare ... env -i ... SECRET=TOPSECRET ...` (and every
   other variable of the session). Security issue added by this change.
   Hand the environment over without argv (for example a mode-0600 file in
   a private mktemp directory read back after setpriv, or a short allowlist
   of the HFS_* and test variables the scripts need), and add a test that
   no environment value appears in the sudo argv.
2. tools/lab/nfs-guard.sh:162 (and the claims at :18-21 and in
   docs/Test-automation.md "Local NFS runs" item 3): the watchdog sums field
   $5 of the per-op mountstats lines. The kernel format is
   `OP: ops ntrans timeouts bytes_sent bytes_recv queue rtt execute errors`,
   so $5 is bytes SENT, not "bytes received in replies". Per-op stats are
   added when an RPC completes, including a soft-mount RPC that timed out
   with no reply. With timeo=30,retrans=2 a client retrying against a
   stopped server completes a timed-out RPC every few seconds (writeback
   keeps retrying), each one counts as progress, and the watchdog never
   stops the server: the case it exists for. The doc claim is false. Use
   $6 (bytes_recv), and add a test that feeds the awk a mountstats sample
   (make the path a parameter) with growing bytes_sent and fixed
   bytes_recv and expects no progress.

NON-BLOCKING:
- Fails open on a stale variable: nfs-guard.sh:48-50 and 70. Any
  HFS_NFS_GUARD_HOST_NS value that differs from the current namespace skips
  the unshare, and nfs_guard_mktemp's check accepts it too. Seen: with
  HFS_NFS_GUARD_HOST_NS=bogus the probe runs in the host namespace
  (mnt:[4026531832]). This needs the caller to set the variable, so it is a
  "mistake" case, but the rule was to fail closed. Better: have the outer
  process pass its namespace in a way the caller cannot preset (an argument
  checked against the parent's /proc/PPID/ns/mnt, or a run token), or at
  least refuse when the variable is set on first entry.
- Watchdog against an exited but unreaped server: _nfs_guard_gone uses
  kill -0, which succeeds on a zombie. When the script is itself blocked
  (in D state it cannot reap), a server that exited on SIGTERM gets
  SIGQUIT and SIGKILL and the log says "still running after SIGQUIT;
  SIGKILL". Seen with a never-reaping parent: SIGTERM ended the stub at
  once, the log still shows SIGQUIT and SIGKILL. Harmless (the PID is held
  by the zombie, so no reuse), but the log is false and SIGKILL is no
  longer "last resort". Use _nfs_guard_running in _nfs_guard_gone.
- The non-root path (sudo -n unshare + setpriv) has no automated test;
  the commit reports a manual run. A test that runs the probe as a
  nobody-like user when root and sudo are present would catch a dropped
  setpriv, a lost --init-groups or a uid left at 0.
- --init-groups gives the groups in /etc/group, not the caller's live
  groups (newgrp, groups added since login). The comments say "the
  caller's uid and groups". Say "the user's configured groups".
- Run base: a symlink whose target is inside /var/tmp (for example
  /tmp/link -> /var/tmp) is accepted after realpath; the brief said
  symlinks are refused. Safe, since the resolved path is used, but say so
  in the doc. The check-then-mktemp race on a user-owned subdirectory of
  /var/tmp is left, which matches "guards against mistakes".
- Freeing a D-state client could not be proven here (the container kernel
  has no NFS client; the stub server and mount double show the sequence
  only). The orchestrator must run each script once on the laptop with the
  server SIGSTOPped mid-write and confirm: the WATCHDOG lines, the client
  gets EIO/ETIMEDOUT, the first plain umount succeeds. The rocky-only
  HFS_NFS3_DIAG_MOUNT=hard mode is not freed by stopping the server.
- nfs3-f1-diag.sh repeat mode still writes its summary log under
  ${TMPDIR:-/tmp} (log only, no mount). Fine, but the "TMPDIR is not
  used" line in nfs-guard.sh is broader than the code.
- 855 must adopt for tools/lab/nfs5-daemon.sh: source nfs-guard.sh; call
  nfs_guard_enter "$0" "$@" after the preflight and before any mktemp or
  mount; nfs_guard_mktemp for the run directory; nfs_guard_watchdog_start
  "$RUN" "--dir $RUN/" N; nfs_guard_server on every start and stop of the
  daemon; nfs_guard_progress in say; nfs_guard_watchdog_stop in cleanup.
  GuardWiring and HungServer pick up any tools/lab/nfs*.sh, so 855 must
  pass both (and the fixes above, once merged).
- Docs: docs/Test-automation.md is 483 lines, 31469 bytes, under the
  limits; check_doc_size and check_readme_size pass.

Verdict: BLOCKED
```

# Review round 2 for task 665

Fix commit 7826841 on `claude/task-665-homelabfs-uqygjd`, merged into
`665-review-1`. Host: `vm`. Only the two round-1 blockers were checked.

```text
Review round 2 for task 665
Checks run:
- (cd tools/lab && python3 -m unittest test_nfs_scripts test_nfs_guard),
  root: 53 tests, OK (1 skipped: RealSudoPath needs HFS_TEST_SUDO_USER).
  HFS_TEST_SUDO_USER=rv ... RealSudoPath: OK. bash -n nfs*.sh: OK.
- Blocker 1 (env on sudo argv): the SECRET=TOPSECRET HFS_X=HFSVAL probe
  was rerun as a non-root sudo user and as root. ps shows no value on any
  sudo/unshare/setpriv line; the only hits are my own su/sh command lines.
  Inside the run: SECRET and GH_TOKEN unset, HFS_X kept (allowlist), uid,
  gid and saved ids are the caller's, capabilities 0, new mount namespace,
  args 'a b' and '$(id)' passed literally. The allowlist fails closed:
  names not on it are dropped, and HFS_NFS_GUARD_* from the caller are
  refused. The hand-over file is 0600 and is checked for owner and mode
  after setpriv. A preset HFS_NFS_GUARD_HOST_NS=bogus plus
  HFS_NFS_GUARD_PID=1 still enters a new namespace (the round-1 fail-open
  is fixed too). Mutant: writing every variable to the hand-over file
  (allowlist off) -> 1 failure.
- Blocker 2 (bytes_recv): _nfs_guard_rx on a mountstats sample with
  bytes_sent 1000 -> 9000 and bytes_recv fixed gives 8400 -> 8400 (no
  progress); bytes_recv 400 -> 900 gives 8400 -> 8900. Paused server:
  SIGSTOPped server, a feeder that grows only bytes_sent every 0.5 s,
  HFS_NFS_WATCHDOG=3: "no progress for 3 s; SIGTERM to server PID",
  server exited 143 after 4 s. Mutant $6 -> $5: 5 failures.
- Doc claims: nfs-guard.sh header and docs/Test-automation.md "Local NFS
  runs" items 1-3 now say what the code does (allowlist through a 0600
  file, never on a command line; setpriv --init-groups = configured
  groups; symlink followed and accepted only inside /var/tmp or /run;
  bytes_recv, not bytes_sent). True against the code and the probes above.
  The _nfs_guard_gone zombie fix from round 1 (non-blocking) is in too.

BLOCKING: none
NON-BLOCKING:
- In this container the loader's `bash -c` printed
  "nfs-guard: /root/.bashrc: Permission denied" on the non-root path,
  because it starts with sudo's environment (HOME=/root) before
  _nfs_guard_load clears it. Harmless here; if it shows on the laptop,
  start the loader with `bash --norc --noprofile -c` or set HOME on the
  setpriv line.
- RealSudoPath is skipped unless HFS_TEST_SUDO_USER is set; the
  orchestrator's laptop run should set it.
Verdict: PASS
```
