# REVIEW ta5: exclusivity and crash review

Review round 1 for ta5. Commits `92d12622` and `f69e11e7`. Report only; no code changed.
No lab host was contacted. Drop this file at merge.

**Verdict: BLOCKED** by three faults of *answering*. Exclusivity itself held in every
attack: never two servers, nothing acknowledged was lost.

## Checks run

| Check | Result |
|---|---|
| `go test -race -count=1 ./internal/daemoncli ./internal/csirecord` | ok (73 s, 37 s) |
| `go vet` of both and `cmd/homelabfs`, Linux and FreeBSD amd64 | clean |
| `golangci-lint run` on the three packages | 0 issues |
| `doc_index.py check` | only `REPORT-ta5.md` (and now this file) is not in the index; both go at merge |
| `check_links.py --live` | ok, 194 files |
| `crap-check.sh` | not available in this container |
| Own attack tests, real processes, real daemon and etcd | below |

## BLOCKING

**B1. A planned restart with a bad configuration cuts a healthy daemon off.**
`supervise.go:413-416` stops the daemon on SIGHUP without looking at the configuration;
`prepare` (`:155`) reads it only once the daemon is gone.
- Seen: real daemon, stage recorded, guest answered 0. Configuration file overwritten with a
  typo, SIGHUP. The daemon ended cleanly, then `refusing`, reason `configuration: invalid
  character 'y'...`, and the guest got status 5 (`NFS3ERR_IO`).
- Why it matters: a final error, and dropped unwritten pages, although the daemon would have
  gone on serving. SIGHUP is also how an operator applies a corrected certificate path.
- It contradicts CSI-supervisor.md, "SIGHUP while the daemon serves": "The guest waits and
  gets no `NFS3ERR_IO`. If the old one does not end cleanly: refuse-all". The old one did end
  cleanly. While refusing, the same check is made first; while serving it is not.
- Fix: make `prepare`'s checks, without the socket part, before SIGTERM; if they fail, log
  and keep the daemon. Test it.

**B2. A volume whose parent directory is missing leaves nobody answering.**
`cli.go:82` calls `loadConfig`, whose `checkPath` (`config.go:166`) needs every parent of
`volume_dir`. The supervisor exits before it can refuse.
- Seen: stage recorded, `volume_dir` = `.../pool/volume` with `pool` missing: exit status 1,
  `lstat .../pool: no such file or directory`, no listener. With only the last component
  missing (`volume_dir` or `control_dir`) it refuses correctly.
- Why it matters: a pool or dataset that was not mounted after a boot is the most likely
  volume that cannot be opened. The acceptance criterion says that this "starts refuse-all on
  the same address and port"; the spec's table says the same.
- `TestSuperviseUnopenableVolume` moves only `volume.json`, so it does not see this.
- Fix: load the supervisor's own configuration without touching the volume;
  `loadStatusConfig` already does that. The child still checks everything.

**B3. Two states without an answer have no bound, and the operator is not told.**
- (a) *The volume's disk hangs at the start.* The same `loadConfig` blocks in `lstat`. Seen
  with a FUSE file system that does not reply: after 8 s no listener, no state line, an empty
  log. By reading, `prepare` at `supervise.go:155` has the same hole after a planned restart:
  no listener is up and nothing bounds it (`superviseReadyTimeout` starts later).
  The B2 fix covers the start; `prepare` needs a bound, then refuse-all.
- (b) *The daemon survives SIGKILL* (blocked in the kernel, as on a suspended pool). Seen with
  the child blocked in `lstat` on that file system: SIGQUIT, SIGKILL, then nothing more. No
  listener, no state line at all, and no reminder although the interval was set to 0.2 s.
  `serve` (`:390-399`) does nothing once `next` is empty. Waiting is right, because that
  process still has the lock. Silence is not.
- The spec is false here: "repeated every minute while the export is not served" and "Only
  `waiting` and `unanswered` can mean that nobody answers". While a daemon is stopping or
  starting, the last line still says `serving`, for up to 60 s and 2.5 min.
- Fix: a state line when the daemon is being started or ended, the reminder in `serve` too,
  and the bounds in the spec.

## NON-BLOCKING

1. **SIGKILL against the cited rule.** The spec says it implements NFS7 plan §5.3, which says
   "no `SIGKILL`": a daemon that survives SIGQUIT stays for inspection. SIGKILL is safe for the
   volume (see the storm), so it can stay, but the spec should name the difference and why.
2. **"The supervisor is killed: the daemon goes on" is not true during a start.** The ready
   line goes to a pipe of the dead supervisor, and the daemon dies just after it began to
   serve (SIGPIPE, by reading). Seen in 13 of 20 kills timed into or just after the start. The next supervisor
   recovers, so only the text is wrong; or give the child a stdout that survives.
3. **A stop signal to the whole service.** With SIGTERM to both processes (systemd's default
   `KillMode=control-group`, or init's signal to all), the stop is refused and yet the guest
   gets `NFS3ERR_IO`, because the daemon obeyed. Seen. The spec should require that a stop
   signals the supervisor only (`KillMode=mixed` or `process`).
4. **The refusal is not durable.** The code comment (`supervise.go:19-20`) says that only an
   operator brings the daemon back. A supervisor that is killed while refusing and restarted by
   rc or systemd starts the daemon by itself. The spec's table says so; the comment does not. An
   automatic restart of the supervisor would bring back the crash loop that the spec rejects.
5. **SIGHUP also means a lost terminal.** Started by hand over ssh, a dropped session counts
   as the operator's order to start the daemon. By reading. State it, or advise `nohup`/`daemon(8)`.
6. **Socket of a cloned volume.** "Every process that makes this socket holds" this lock is
   false for a copy with the same volume ID and control directory: another `volume.json`,
   another lock. Seen: a socket between `bind` and `listen` was removed through the clone. A
   listening one is kept by the connection test. On FreeBSD a full backlog also answers
   ECONNREFUSED (from memory, not run), so the test is weaker there. Needs a copied volume and
   a tiny window; name it in the spec.
7. **`waiting` gives no PID** of the daemon that has the lock, so the operator must search for
   it, and if that daemon hangs the wait has no end. The spec names the endless wait.
8. **A recovery longer than 2 min can never finish:** each SIGHUP ends in the same SIGQUIT.
   The limit is not configurable.
9. **A missing or broken `nfs_csi` file** at the start also ends in exit 1 with nobody
   answering (seen), though address and client are known. The spec should say so and
   name `nfs-serve --refuse-all`.
10. **CSI.md K01** says in one cell that after a crash the mounts wait and the daemon
    restarts, and that the guest gets `NFS3ERR_IO`. Split crash from planned restart.

## The eight questions

1. **Two servers: none found.** 114 rounds in 35 s with a real daemon and etcd: SIGKILL of the
   supervisor, of the daemon, of the daemon 0-12 ms into its clean stop, SIGHUP, SIGTERM; each
   beside a hand-started `nfs-serve` or a second `nfs-supervise`, some leaving orphans. At most
   one listener at any sample (about every 1 ms); 96 acknowledged creates, 0 lost. PID reuse: the supervisor
   signals only its unreaped child. Descriptors: locks and listeners are close-on-exec, and the
   daemon starts no process. Between fork and exec a copy of the lock exists for a moment;
   that only delays a taker.
2. **Handover.** 8 planned restarts under creates: no error, 0 lost, longest wait 0.2 s. Gaps
   without a bound: B3. Wrong final error: B1. After a crash, a call that was done but whose
   reply was lost can get `NFS3ERR_IO`; that follows from refuse-all and is within NFSv3.
3. **SIGTERM refused.** It cannot block a shutdown for ever, by reading: rc gives up
   (`rcshutdown_timeout`, 90 s by default), then init sends SIGTERM to all and SIGKILL. A manual
   `service stop` would wait without end. In init's SIGTERM phase item 3 applies. The spec
   leaves this to the operator's procedure but gives no times. A late stage was never
   missed: 12 races of a real `Stage` with SIGTERM gave 11 exits without a stage and, in the
   one where it was recorded, a refused stop and the daemon back.
4. **SIGKILL in the clean stop:** safe for the volume in the storm. See item 1.
5. **Stale socket:** a live socket, a foreign file and a volume in use are kept. The one hole
   is item 6. Link attacks need the daemon's own uid.
6. **No restart by itself:** I agree with this default; it follows §5.3 and is the only one
   that cannot loop. The cost is real: no unstage until an operator acts, and only a log line
   and a state line tell them. An alarm on `refusing` should exist before any canary use.
7. **FreeBSD, by reading only:** `flock` on a directory and its release at the last close
   match Linux. Go sets SO_REUSEADDR, which there still refuses a second listener on the same
   address and port, and wildcard addresses are refused by the configuration. Go
   guards signals against a reaped child. No fault found; nothing was run.
8. **Default path unchanged:** `cli.go` adds one name, one flag check and one branch before
   the existing ones; `nfsserve.go`, `nfscsi.go` and `lifecycle.go` have no change. The only
   visible difference is the usage text.

## Not checked

FreeBSD at run time; a kernel NFS client (the guest was the tests' RPC client);
`prepare` hanging after a planned restart (B3a, by reading); CRAP score. The author's 13
mutants were not repeated.

Verdict: BLOCKED
